package mesh

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/calabinet/calabi/apps/client/internal/hostnet"
	"github.com/calabinet/calabi/pkg/mesh-proto/stun"
)

// NATType classifies the host's observed NAT behavior.
type NATType string

const (
	NATOpen               NATType = "open"
	NATFullCone           NATType = "full_cone"
	NATRestrictedCone     NATType = "restricted_cone"
	NATPortRestrictedCone NATType = "port_restricted_cone"
	NATCone               NATType = "cone"
	NATSymmetric          NATType = "symmetric"
	NATUDPBlocked         NATType = "udp_blocked"
	NATUnknown            NATType = "unknown"
)

// HolePunchVerdict summarizes whether peer-to-peer UDP hole punching is expected
// to work from this network.
type HolePunchVerdict string

const (
	HolePunchDirect    HolePunchVerdict = "direct"
	HolePunchSupported HolePunchVerdict = "supported"
	HolePunchLimited   HolePunchVerdict = "limited"
	HolePunchBlocked   HolePunchVerdict = "blocked"
	HolePunchUnknown   HolePunchVerdict = "unknown"
)

// NATReport is the JSON payload served by GET /v1/netcheck across desktop
// (platform & standalone) and mobile clients. It is strictly on-demand and must
// never be forwarded to control-plane telemetry.
type NATReport struct {
	NATType     NATType          `json:"nat_type"`
	HolePunch   HolePunchVerdict `json:"hole_punch"`
	OverlayIP   string           `json:"overlay_ip,omitempty"`
	LocalIP     string           `json:"local_ip,omitempty"`
	LocalIPs    []string         `json:"local_ips,omitempty"`
	PublicIP    string           `json:"public_ip,omitempty"`
	PublicPort  uint16           `json:"public_port,omitempty"`
	IPv6        string           `json:"ipv6,omitempty"`
	PortVaries  *bool            `json:"port_varies,omitempty"`
	ProbeSource string           `json:"probe_source,omitempty"`
	ProbedAt    time.Time        `json:"probed_at"`
	DurationMS  int64            `json:"duration_ms"`
	ServersUsed int              `json:"servers_used"`
	Detail      string           `json:"detail,omitempty"`
}

// NATCheckOptions configures one on-demand CheckNAT run.
type NATCheckOptions struct {
	// OverlayIP is the node's own mesh overlay IP (100.64.x.x), echoed into the
	// report for display convenience.
	OverlayIP string
	// STUNServers are own Edge STUN host:port endpoints from the live DERP map.
	// Stage 1 uses up to 2 distinct IPv4 servers from this list.
	STUNServers []string
	// RFC5780Servers are optional dual-IP RFC 5780 STUN servers (used in Stage 2
	// to distinguish NAT1/NAT2/NAT3). When empty and AllowPublicSTUN is true,
	// DefaultPublicRFC5780Servers is used.
	RFC5780Servers []string
	// AllowPublicSTUN permits Stage 2 fallback to DefaultPublicRFC5780Servers.
	// Must be false in self-hosted / standalone mode so the client never contacts
	// third-party public STUN servers.
	AllowPublicSTUN bool
	// AttemptTimeout overrides the per-UDP-attempt timeout (default 750ms).
	AttemptTimeout time.Duration
	// allowSameIPForTest relaxes distinct-IP requirements for loopback unit
	// tests on platforms (like macOS) where only 127.0.0.1 is bound on lo0.
	allowSameIPForTest bool
}

// DefaultPublicRFC5780Servers are public dual-IP RFC 5780 STUN servers used
// ONLY in platform mode when no platform-owned RFC 5780 STUN server is
// advertised via enrollment (or configured via CALABI_RFC5780_STUN).
var DefaultPublicRFC5780Servers = []string{
	"stun.easybell.de:3478",
	"stun.voipgate.com:3478",
}

// DefaultPublicMappingSTUNServers are reliable public RFC 5389 STUN servers
// used ONLY in platform mode (AllowPublicSTUN=true) when Stage 1 has no own
// Edge STUN servers (e.g. before connecting to mesh) or when two Edge regions
// saw different public egress IPs due to router split-routing/proxy rules.
var DefaultPublicMappingSTUNServers = []string{
	"stun.chat.bilibili.com:3478",
	"stun.hitv.com:3478",
	"stun.douyucdn.cn:18000",
	"stun.miwifi.com:3478",
	"stun.cloudflare.com:3478",
	"stun.l.google.com:19302",
}

const (
	defaultNATAttemptTimeout = 1000 * time.Millisecond
	natCheckTotalTimeout     = 10 * time.Second
)

// CheckNAT performs a two-stage on-demand NAT and IP diagnostic:
//
//   - Stage 1 (Mapping): sends RFC 5389 Binding Requests from a single UDP4
//     socket to up to 2 distinct IPv4 Edge STUN servers to classify open,
//     symmetric (NAT4), cone (NAT1-3), or udp_blocked.
//   - Stage 2 (Filtering): when Stage 1 reports cone (or had <2 servers and
//     RFC 5780 servers are allowed), runs RFC 5780 CHANGE-REQUEST tests to
//     refine cone into full_cone (NAT1), restricted_cone (NAT2), or
//     port_restricted_cone (NAT3). If Stage 2 is unavailable or disabled, it
//     degrades cleanly to Stage 1's honest result.
func CheckNAT(ctx context.Context, opts NATCheckOptions) (report NATReport) {
	start := time.Now()
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, natCheckTotalTimeout)
		defer cancel()
	}
	attemptTimeout := opts.AttemptTimeout
	if attemptTimeout <= 0 {
		attemptTimeout = defaultNATAttemptTimeout
	}

	report = NATReport{
		NATType:     NATUnknown,
		HolePunch:   HolePunchUnknown,
		OverlayIP:   strings.TrimSpace(opts.OverlayIP),
		ProbeSource: "none",
		ProbedAt:    time.Now().UTC(),
	}
	defer func() {
		report.ProbedAt = time.Now().UTC()
		report.DurationMS = time.Since(start).Milliseconds()
		report.HolePunch = verdictForNAT(report.NATType)
	}()

	edgeEndpoints := resolveUniqueIPv4Endpoints(ctx, opts.STUNServers, 3, opts.allowSameIPForTest)

	var hintIP netip.Addr
	if len(edgeEndpoints) > 0 {
		hintIP = edgeEndpoints[0].Addr()
	}
	localV4, allLocalV4, globalV6 := discoverLocalAddrs(ctx, hintIP)
	if localV4.IsValid() {
		report.LocalIP = localV4.String()
	}
	if len(allLocalV4) > 0 {
		report.LocalIPs = make([]string, 0, len(allLocalV4))
		for _, ip := range allLocalV4 {
			report.LocalIPs = append(report.LocalIPs, ip.String())
		}
	}
	if globalV6.IsValid() {
		report.IPv6 = globalV6.String()
	}

	// Stage 1: Mapping probe against own Edge STUN servers.
	// Probe up to 3 resolved Edge servers on one local UDP4 socket; if we mix a
	// LAN self-hosted Edge (returning a private mapped IP) with public platform
	// Edges, prefer the public-mapped samples so we never falsely report NAT4.
	var stage1Mapped []stun.BindingDetail
	var stage1Servers []netip.AddrPort
	var stage1LocalPort uint16

	if len(edgeEndpoints) > 0 {
		var allMapped []stun.BindingDetail
		var allServers []netip.AddrPort
		pc, err := hostnet.ListenConfig().ListenPacket(ctx, "udp4", ":0")
		if err == nil {
			if ua, ok := pc.LocalAddr().(*net.UDPAddr); ok {
				stage1LocalPort = uint16(ua.Port)
			}
			for _, ep := range edgeEndpoints {
				d, _, ok := stunProbeOnce(ctx, pc, ep, stun.BindingRequest, nil, attemptTimeout, 2)
				if ok {
					allMapped = append(allMapped, d)
					allServers = append(allServers, ep)
					if countPublicMapped(allMapped) >= 2 {
						break
					}
				}
			}
			_ = pc.Close()
		}
		stage1Mapped, stage1Servers = selectStage1Samples(allMapped, allServers)
	}

	report.ServersUsed = len(stage1Mapped)
	stage1ConfirmedCone := false

	switch len(stage1Mapped) {
	case 0:
		if len(edgeEndpoints) > 0 {
			// Edge STUN servers resolved, yet none answered.
			report.NATType = NATUDPBlocked
			report.ProbeSource = "edge"
			report.Detail = "edge_stun_timeout"
			return report
		}
	case 1:
		m1 := stage1Mapped[0].Mapped
		report.PublicIP = m1.Addr().String()
		report.PublicPort = m1.Port()
		report.ProbeSource = "edge"
		if isDirectPublicMatch(localV4, stage1LocalPort, m1) {
			report.NATType = NATOpen
			v := false
			report.PortVaries = &v
			return report
		}
		// If this single Edge STUN server itself advertises RFC 5780 OTHER-ADDRESS,
		// run Stage 2 directly against it without touching any third-party server.
		if hasDistinctOther(stage1Servers[0], stage1Mapped[0].Other, opts.allowSameIPForTest) {
			if refined, ok := runRFC5780Server(ctx, stage1Servers[0], localV4, m1.Addr(), attemptTimeout, opts.allowSameIPForTest, nil); ok && refined.natType != NATUnknown {
				mergeRFC5780(&report, refined, "calabi_rfc5780")
				return report
			}
		}
		// Only 1 Edge answered (e.g. a second overseas Edge timed out on mobile Wi-Fi).
		// In platform mode, confirm mapping on the same egress IP m1.Addr() using
		// reliable public STUN servers so we still establish Cone/Symmetric on the
		// real egress instead of falling back blindly into Stage 2.
		if opts.AllowPublicSTUN {
			if sameIPVary, ok := probeSameEgressMapping(ctx, m1.Addr(), DefaultPublicMappingSTUNServers, attemptTimeout, opts.allowSameIPForTest); ok {
				report.PortVaries = &sameIPVary
				report.ServersUsed = 2
				if sameIPVary {
					report.NATType = NATSymmetric
					report.Detail = "port_varies"
					return report
				}
				report.NATType = NATCone
				stage1ConfirmedCone = true
				break
			}
		}
		report.Detail = "single_stun_server"
	default:
		m1 := stage1Mapped[0].Mapped
		m2 := stage1Mapped[1].Mapped
		report.PublicIP = m1.Addr().String()
		report.PublicPort = m1.Port()
		report.ProbeSource = "edge"
		ipVaries := m1.Addr() != m2.Addr()
		portVaries := m1.Port() != m2.Port()
		varies := ipVaries || portVaries
		// A single ephemeral port on Linux MASQUERADE / carrier CGNAT can hit a
		// one-off port collision on one server and look symmetric. Confirm on one
		// fresh local UDP4 socket before declaring NAT4.
		if !ipVaries && portVaries {
			if confirmedVaries, ok := confirmMappingVaries(ctx, stage1Servers[0], stage1Servers[1], attemptTimeout); ok {
				varies = confirmedVaries
			}
		}
		report.PortVaries = &varies
		if !varies && isDirectPublicMatch(localV4, stage1LocalPort, m1) {
			report.NATType = NATOpen
			return report
		}
		if varies {
			// When two Edge regions saw DIFFERENT public egress IPs (e.g. a
			// router splitting domestic vs overseas traffic through a proxy),
			// avoid falsely labeling a normal Cone broadband line as NAT4: in
			// platform mode, verify mapping consistency against public STUN
			// servers sharing the home Edge's egress IP m1.Addr().
			if ipVaries && opts.AllowPublicSTUN {
				if sameIPVary, ok := probeSameEgressMapping(ctx, m1.Addr(), DefaultPublicMappingSTUNServers, attemptTimeout, opts.allowSameIPForTest); ok {
					report.PortVaries = &sameIPVary
					if !sameIPVary {
						report.NATType = NATCone
						report.Detail = "split_egress_verified"
						stage1ConfirmedCone = true
						break
					}
					report.NATType = NATSymmetric
					report.Detail = "port_varies"
					return report
				}
			}
			report.NATType = NATSymmetric
			if ipVaries {
				report.Detail = "public_ip_varies"
			} else {
				report.Detail = "port_varies"
			}
			return report
		}
		report.NATType = NATCone
		stage1ConfirmedCone = true
	}

	// If Stage 1 had no own Edge STUN servers (e.g. before connecting to mesh)
	// and public STUN is allowed (platform mode), run a shared-socket mapping
	// probe across reliable public STUN servers first so we can reliably
	// classify Open / Cone / Symmetric on the user's real egress IP even if
	// RFC 5780 servers are unreachable or routed through an overseas proxy.
	if len(stage1Mapped) == 0 && len(edgeEndpoints) == 0 && opts.AllowPublicSTUN && len(opts.RFC5780Servers) == 0 && strings.TrimSpace(os.Getenv("CALABI_RFC5780_STUN")) == "" {
		if pubRes, ok := probePublicMapping(ctx, localV4, DefaultPublicMappingSTUNServers, attemptTimeout, opts.allowSameIPForTest); ok {
			report.PublicIP = pubRes.mapped.Addr().String()
			report.PublicPort = pubRes.mapped.Port()
			report.ProbeSource = "public_stun"
			report.ServersUsed = pubRes.serversUsed
			report.PortVaries = pubRes.portVaries
			report.Detail = pubRes.detail
			report.NATType = pubRes.natType
			if pubRes.natType == NATOpen || pubRes.natType == NATSymmetric {
				return report
			}
			if pubRes.natType == NATCone {
				stage1ConfirmedCone = true
			}
		}
	}

	// Stage 2: RFC 5780 filtering probe (and mapping fallback when Stage 1 had <2 servers).
	// Priority:
	//   1. CALABI_RFC5780_STUN env var ("off" disables Stage 2; otherwise comma-separated host:port)
	//   2. opts.RFC5780Servers (e.g. platform-advertised nat_stun_addr from enrollment)
	//   3. Platform mode only (AllowPublicSTUN=true): DefaultPublicRFC5780Servers fallback.
	// When the platform has not configured nat_stun_addr, clients never touch any
	// unconfigured platform STUN domain and go directly to the public fallback.
	type rfc5780Candidate struct {
		addr   string
		source string
	}
	var candidates []rfc5780Candidate
	envOverride := strings.TrimSpace(os.Getenv("CALABI_RFC5780_STUN"))
	if !strings.EqualFold(envOverride, "off") {
		if envOverride != "" {
			for _, raw := range strings.Split(envOverride, ",") {
				if s := strings.TrimSpace(raw); s != "" {
					candidates = append(candidates, rfc5780Candidate{addr: s, source: "calabi_rfc5780"})
				}
			}
		} else {
			for _, raw := range opts.RFC5780Servers {
				if s := strings.TrimSpace(raw); s != "" {
					candidates = append(candidates, rfc5780Candidate{addr: s, source: "calabi_rfc5780"})
				}
			}
		}
		if opts.AllowPublicSTUN {
			for _, s := range DefaultPublicRFC5780Servers {
				candidates = append(candidates, rfc5780Candidate{addr: s, source: "public_rfc5780"})
			}
		}
	}
	if len(candidates) == 0 {
		if report.NATType == NATUnknown && len(edgeEndpoints) == 0 {
			report.Detail = "no_stun_servers"
		}
		return report
	}

	var knownVaries *bool
	if stage1ConfirmedCone {
		v := false
		knownVaries = &v
	}
	resolvedAny := false
	anyUDPResponse := len(stage1Mapped) > 0
	var fallbackMapped netip.AddrPort
	var fallbackSource string
	var responsiveStage2 []netip.AddrPort
	seenStage2IP := make(map[netip.Addr]bool)
	seenStage2EP := make(map[netip.AddrPort]bool)
	var expectedPublicIP netip.Addr
	if report.PublicIP != "" {
		if parsed, err := netip.ParseAddr(report.PublicIP); err == nil {
			expectedPublicIP = parsed.Unmap()
		}
	}
	for _, cand := range candidates {
		if ctx.Err() != nil {
			break
		}
		eps := resolveUniqueIPv4Endpoints(ctx, []string{cand.addr}, 1, opts.allowSameIPForTest)
		if len(eps) == 0 {
			continue
		}
		if opts.allowSameIPForTest {
			if seenStage2EP[eps[0]] {
				continue
			}
			seenStage2EP[eps[0]] = true
		} else {
			if seenStage2IP[eps[0].Addr()] {
				continue
			}
			seenStage2IP[eps[0].Addr()] = true
		}
		resolvedAny = true
		refined, ok := runRFC5780Server(ctx, eps[0], localV4, expectedPublicIP, attemptTimeout, opts.allowSameIPForTest, knownVaries)
		if refined.testIOK {
			anyUDPResponse = true
			responsiveStage2 = append(responsiveStage2, eps[0])
			if !fallbackMapped.IsValid() && refined.mapped.IsValid() {
				fallbackMapped = refined.mapped
				fallbackSource = cand.source
			}
		}
		if ok && refined.natType != NATUnknown {
			mergeRFC5780(&report, refined, cand.source)
			return report
		}
	}

	// Stage 2 did not yield a full RFC 5780 answer. If Stage 1 had no servers
	// (e.g. before connecting to mesh) and >=2 Stage 2 servers answered plain
	// Test I (even without OTHER-ADDRESS), compare their mapping on one shared
	// socket so we still report honest Cone/Symmetric instead of false udp_blocked.
	if report.NATType == NATUnknown && len(stage1Mapped) == 0 {
		if len(responsiveStage2) >= 2 && ctx.Err() == nil {
			if mapped1, mapped2, localPort, ok := probePairOnOneSocket(ctx, responsiveStage2[0], responsiveStage2[1], attemptTimeout); ok {
				report.PublicIP = mapped1.Addr().String()
				report.PublicPort = mapped1.Port()
				report.ProbeSource = fallbackSource
				report.ServersUsed = 2
				varies := mapped1.Addr() != mapped2.Addr() || mapped1.Port() != mapped2.Port()
				if mapped1.Addr() == mapped2.Addr() && mapped1.Port() != mapped2.Port() {
					if confirmedVaries, ok := confirmMappingVaries(ctx, responsiveStage2[0], responsiveStage2[1], attemptTimeout); ok {
						varies = confirmedVaries
					}
				}
				report.PortVaries = &varies
				switch {
				case !varies && isDirectPublicMatch(localV4, localPort, mapped1):
					report.NATType = NATOpen
				case varies:
					report.NATType = NATSymmetric
					if mapped1.Addr() != mapped2.Addr() {
						report.Detail = "public_ip_varies"
					} else {
						report.Detail = "port_varies"
					}
				default:
					report.NATType = NATCone
					report.Detail = "rfc5780_unavailable"
				}
				return report
			}
		}
		if anyUDPResponse {
			// At least one STUN server replied over UDP: UDP is NOT blocked.
			if fallbackMapped.IsValid() {
				report.PublicIP = fallbackMapped.Addr().String()
				report.PublicPort = fallbackMapped.Port()
				report.ProbeSource = fallbackSource
				if report.ServersUsed < 1 {
					report.ServersUsed = 1
				}
			}
			report.Detail = "rfc5780_unavailable"
			return report
		}
		if !resolvedAny {
			report.Detail = "stun_dns_failed"
		} else if ctx.Err() != nil {
			report.Detail = "stun_timeout"
		} else {
			report.NATType = NATUDPBlocked
			report.ProbeSource = "rfc5780"
			report.Detail = "stun_timeout"
		}
	}
	return report
}

type rfc5780Result struct {
	natType    NATType
	mapped     netip.AddrPort
	portVaries *bool
	usedOther  bool
	testIOK    bool
	detail     string
}

func countPublicMapped(list []stun.BindingDetail) int {
	n := 0
	for _, d := range list {
		if d.Mapped.IsValid() && !d.Mapped.Addr().IsPrivate() {
			n++
		}
	}
	return n
}

func selectStage1Samples(mapped []stun.BindingDetail, servers []netip.AddrPort) ([]stun.BindingDetail, []netip.AddrPort) {
	if len(mapped) <= 1 {
		return mapped, servers
	}
	var pubM []stun.BindingDetail
	var pubS []netip.AddrPort
	for i, d := range mapped {
		if d.Mapped.IsValid() && !d.Mapped.Addr().IsPrivate() {
			pubM = append(pubM, d)
			pubS = append(pubS, servers[i])
		}
	}
	if len(pubM) > 0 {
		if len(pubM) > 2 {
			return pubM[:2], pubS[:2]
		}
		return pubM, pubS
	}
	if len(mapped) > 2 {
		return mapped[:2], servers[:2]
	}
	return mapped, servers
}

func probePairOnOneSocket(ctx context.Context, s1, s2 netip.AddrPort, attemptTimeout time.Duration) (netip.AddrPort, netip.AddrPort, uint16, bool) {
	pc, err := hostnet.ListenConfig().ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return netip.AddrPort{}, netip.AddrPort{}, 0, false
	}
	defer pc.Close()
	var localPort uint16
	if ua, ok := pc.LocalAddr().(*net.UDPAddr); ok {
		localPort = uint16(ua.Port)
	}
	d1, _, ok := stunProbeOnce(ctx, pc, s1, stun.BindingRequest, nil, attemptTimeout, 2)
	if !ok {
		return netip.AddrPort{}, netip.AddrPort{}, 0, false
	}
	d2, _, ok := stunProbeOnce(ctx, pc, s2, stun.BindingRequest, nil, attemptTimeout, 2)
	if !ok {
		return netip.AddrPort{}, netip.AddrPort{}, 0, false
	}
	return d1.Mapped, d2.Mapped, localPort, true
}

func confirmMappingVaries(ctx context.Context, s1, s2 netip.AddrPort, attemptTimeout time.Duration) (bool, bool) {
	m1, m2, _, ok := probePairOnOneSocket(ctx, s1, s2, attemptTimeout)
	if !ok {
		return false, false
	}
	return m1.Addr() != m2.Addr() || m1.Port() != m2.Port(), true
}

type publicMappingResult struct {
	natType     NATType
	mapped      netip.AddrPort
	portVaries  *bool
	serversUsed int
	detail      string
}

// probePublicMapping probes reliable public RFC 5389 STUN servers lazily on one
// local UDP4 socket and groups responses by observed public IP so split-routed
// domestic vs overseas egresses never pollute each other.
func probePublicMapping(
	ctx context.Context,
	localV4 netip.Addr,
	servers []string,
	attemptTimeout time.Duration,
	allowSameIP bool,
) (publicMappingResult, bool) {
	if len(servers) == 0 {
		return publicMappingResult{}, false
	}
	pc, err := hostnet.ListenConfig().ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return publicMappingResult{}, false
	}
	defer pc.Close()
	var localPort uint16
	if ua, ok := pc.LocalAddr().(*net.UDPAddr); ok {
		localPort = uint16(ua.Port)
	}

	type sample struct {
		server netip.AddrPort
		mapped netip.AddrPort
	}
	byIP := make(map[netip.Addr][]sample)
	seenIP := make(map[netip.Addr]bool)
	seenEP := make(map[netip.AddrPort]bool)
	var first sample
	perAttempt := min(attemptTimeout, 750*time.Millisecond)
	for _, raw := range servers {
		if ctx.Err() != nil {
			break
		}
		eps := resolveUniqueIPv4Endpoints(ctx, []string{raw}, 1, allowSameIP)
		if len(eps) == 0 {
			continue
		}
		ep := eps[0]
		if allowSameIP {
			if seenEP[ep] {
				continue
			}
			seenEP[ep] = true
		} else {
			if seenIP[ep.Addr()] {
				continue
			}
			seenIP[ep.Addr()] = true
		}
		d, _, ok := stunProbeOnce(ctx, pc, ep, stun.BindingRequest, nil, perAttempt, 2)
		if !ok || !d.Mapped.IsValid() {
			continue
		}
		s := sample{server: ep, mapped: d.Mapped}
		if !first.mapped.IsValid() {
			first = s
		}
		ip := d.Mapped.Addr().Unmap()
		byIP[ip] = append(byIP[ip], s)
		if len(byIP[ip]) >= 2 {
			s1, s2 := byIP[ip][0], byIP[ip][1]
			varies := s1.mapped.Port() != s2.mapped.Port()
			if varies {
				if confirmed, cok := confirmMappingVaries(ctx, s1.server, s2.server, perAttempt); cok {
					varies = confirmed
				}
			}
			v := varies
			res := publicMappingResult{
				mapped:      s1.mapped,
				portVaries:  &v,
				serversUsed: 2,
			}
			switch {
			case !varies && isDirectPublicMatch(localV4, localPort, s1.mapped):
				res.natType = NATOpen
			case varies:
				res.natType = NATSymmetric
				res.detail = "port_varies"
			default:
				res.natType = NATCone
			}
			return res, true
		}
	}
	if first.mapped.IsValid() && isDirectPublicMatch(localV4, localPort, first.mapped) {
		v := false
		return publicMappingResult{natType: NATOpen, mapped: first.mapped, portVaries: &v, serversUsed: 1}, true
	}
	return publicMappingResult{}, false
}

// probeSameEgressMapping verifies whether the egress identified by wantIP keeps
// a consistent mapped port across two STUN servers that both observe wantIP.
// Resolves servers lazily so it stops as soon as 2 same-egress answers arrive,
// without stalling on unreachable or overseas DNS entries.
func probeSameEgressMapping(
	ctx context.Context,
	wantIP netip.Addr,
	servers []string,
	attemptTimeout time.Duration,
	allowSameIP bool,
) (bool, bool) {
	if len(servers) < 2 {
		return false, false
	}
	wantIP = wantIP.Unmap()
	pc, err := hostnet.ListenConfig().ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return false, false
	}
	defer pc.Close()
	type sample struct {
		server netip.AddrPort
		mapped netip.AddrPort
	}
	seenIP := make(map[netip.Addr]bool)
	seenEP := make(map[netip.AddrPort]bool)
	var matched []sample
	perAttempt := min(attemptTimeout, 750*time.Millisecond)
	for _, raw := range servers {
		if ctx.Err() != nil {
			break
		}
		eps := resolveUniqueIPv4Endpoints(ctx, []string{raw}, 1, allowSameIP)
		if len(eps) == 0 {
			continue
		}
		ep := eps[0]
		if allowSameIP {
			if seenEP[ep] {
				continue
			}
			seenEP[ep] = true
		} else {
			if seenIP[ep.Addr()] {
				continue
			}
			seenIP[ep.Addr()] = true
		}
		d, _, ok := stunProbeOnce(ctx, pc, ep, stun.BindingRequest, nil, perAttempt, 2)
		if !ok || !d.Mapped.IsValid() || d.Mapped.Addr().Unmap() != wantIP {
			continue
		}
		matched = append(matched, sample{server: ep, mapped: d.Mapped})
		if len(matched) >= 2 {
			varies := matched[0].mapped.Port() != matched[1].mapped.Port()
			if varies {
				if confirmed, cok := confirmMappingVaries(ctx, matched[0].server, matched[1].server, perAttempt); cok {
					varies = confirmed
				}
			}
			return varies, true
		}
	}
	return false, false
}

func mergeRFC5780(report *NATReport, r rfc5780Result, source string) {
	report.NATType = r.natType
	if r.mapped.IsValid() {
		report.PublicIP = r.mapped.Addr().String()
		report.PublicPort = r.mapped.Port()
	}
	if r.portVaries != nil {
		report.PortVaries = r.portVaries
	}
	if source == "" {
		source = "rfc5780"
	}
	report.ProbeSource = source
	report.Detail = r.detail
	if r.usedOther && report.ServersUsed < 2 {
		report.ServersUsed = 2
	} else if report.ServersUsed < 1 {
		report.ServersUsed = 1
	}
}

func runRFC5780Server(
	ctx context.Context,
	primary netip.AddrPort,
	localV4 netip.Addr,
	expectedPublicIP netip.Addr,
	attemptTimeout time.Duration,
	allowSameIPOther bool,
	knownVaries *bool,
) (rfc5780Result, bool) {
	// (Mapping discovery, RFC 5780 §4.3): runs on its own UDP4 socket
	// so contacting OTHER-ADDRESS can never poison the NAT filtering table used
	// by below.
	pcMap, err := hostnet.ListenConfig().ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return rfc5780Result{}, false
	}
	var mapLocalPort uint16
	if ua, ok := pcMap.LocalAddr().(*net.UDPAddr); ok {
		mapLocalPort = uint16(ua.Port)
	}

	// Test I: plain Binding Request to primary IP:Port.
	d1, _, ok := stunProbeOnce(ctx, pcMap, primary, stun.BindingRequest, nil, attemptTimeout, 2)
	if !ok {
		_ = pcMap.Close()
		return rfc5780Result{}, false
	}
	// Fast fail on egress mismatch (e.g. domestic broadband vs overseas proxy):
	// do not spend seconds running Test II/III against a proxy exit IP that
	// cannot represent the user's real broadband NAT.
	if expectedPublicIP.IsValid() && d1.Mapped.IsValid() && d1.Mapped.Addr().Unmap() != expectedPublicIP.Unmap() {
		_ = pcMap.Close()
		return rfc5780Result{mapped: d1.Mapped, testIOK: true}, false
	}
	if isDirectPublicMatch(localV4, mapLocalPort, d1.Mapped) {
		_ = pcMap.Close()
		v := false
		return rfc5780Result{natType: NATOpen, mapped: d1.Mapped, portVaries: &v, testIOK: true}, true
	}

	other := d1.Other
	if !hasDistinctOther(primary, other, allowSameIPOther) {
		_ = pcMap.Close()
		return rfc5780Result{mapped: d1.Mapped, testIOK: true}, false
	}

	// If Stage 1 hasn't already verified mapping independence, probe OTHER-ADDRESS
	// from the exact same mapping socket pcMap.
	portVaries := knownVaries
	if portVaries == nil {
		d2, _, ok := stunProbeOnce(ctx, pcMap, other, stun.BindingRequest, nil, attemptTimeout, 2)
		if !ok {
			_ = pcMap.Close()
			return rfc5780Result{mapped: d1.Mapped, testIOK: true}, false
		}
		ipVaries := d1.Mapped.Addr() != d2.Mapped.Addr()
		pVaries := d1.Mapped.Port() != d2.Mapped.Port()
		v := ipVaries || pVaries
		if !ipVaries && pVaries {
			if confirmed, ok := confirmMappingVaries(ctx, primary, other, attemptTimeout); ok {
				v = confirmed
			}
		}
		portVaries = &v
		if v {
			_ = pcMap.Close()
			detail := "port_varies"
			if ipVaries {
				detail = "public_ip_varies"
			}
			return rfc5780Result{natType: NATSymmetric, mapped: d1.Mapped, portVaries: portVaries, usedOther: true, testIOK: true, detail: detail}, true
		}
	}
	_ = pcMap.Close()

	// (Filtering discovery, RFC 5780 §4.4): MUST use a fresh local UDP4
	// socket that has never sent a datagram to OTHER-ADDRESS, otherwise NAT2/NAT3
	// routers already hold a pinhole for OTHER-ADDRESS and falsely pass Test II.
	pcFilter, err := hostnet.ListenConfig().ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return rfc5780Result{mapped: d1.Mapped, portVaries: portVaries, usedOther: true, testIOK: true}, false
	}
	defer pcFilter.Close()

	// Test II: CHANGE-REQUEST (ChangeIP + ChangePort). A genuine reply must
	// arrive from an alternate IP and alternate port (not primary), proving
	// Endpoint-Independent Filtering (NAT1 Full Cone).
	acceptChangeBoth := func(from netip.AddrPort) bool {
		if !from.IsValid() || from.Port() == primary.Port() {
			return false
		}
		if allowSameIPOther {
			return from == other
		}
		return from.Addr() != primary.Addr()
	}
	if _, _, ok := stunProbeOnce(ctx, pcFilter, primary, func(tx stun.TxID) []byte {
		return stun.BindingRequestChange(tx, true, true)
	}, acceptChangeBoth, attemptTimeout, 2); ok {
		return rfc5780Result{natType: NATFullCone, mapped: d1.Mapped, portVaries: portVaries, usedOther: true, testIOK: true}, true
	}

	// Test III: CHANGE-REQUEST (ChangePort only). A genuine reply must arrive
	// from the same primary IP on an alternate port, proving Address-Restricted
	// Cone (NAT2).
	acceptChangePort := func(from netip.AddrPort) bool {
		if !from.IsValid() || from.Addr() != primary.Addr() || from.Port() == primary.Port() {
			return false
		}
		if allowSameIPOther && from == other {
			return false
		}
		return true
	}
	if _, _, ok := stunProbeOnce(ctx, pcFilter, primary, func(tx stun.TxID) []byte {
		return stun.BindingRequestChange(tx, false, true)
	}, acceptChangePort, attemptTimeout, 2); ok {
		return rfc5780Result{natType: NATRestrictedCone, mapped: d1.Mapped, portVaries: portVaries, usedOther: true, testIOK: true}, true
	}

	// Neither Test II nor Test III returned from the required alternate source,
	// while Test I (and mapping check) succeeded -> Port-Restricted Cone (NAT3).
	return rfc5780Result{natType: NATPortRestrictedCone, mapped: d1.Mapped, portVaries: portVaries, usedOther: true, testIOK: true}, true
}

func stunProbeOnce(
	ctx context.Context,
	pc net.PacketConn,
	server netip.AddrPort,
	buildReq func(stun.TxID) []byte,
	acceptFrom func(from netip.AddrPort) bool,
	attemptTimeout time.Duration,
	attempts int,
) (stun.BindingDetail, netip.AddrPort, bool) {
	dst := net.UDPAddrFromAddrPort(server)
	buf := make([]byte, 1500)
	for range attempts {
		if ctx.Err() != nil {
			return stun.BindingDetail{}, netip.AddrPort{}, false
		}
		tx, err := stun.NewTxID()
		if err != nil {
			return stun.BindingDetail{}, netip.AddrPort{}, false
		}
		if _, err := pc.WriteTo(buildReq(tx), dst); err != nil {
			return stun.BindingDetail{}, netip.AddrPort{}, false
		}
		deadline := time.Now().Add(attemptTimeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		for {
			_ = pc.SetReadDeadline(deadline)
			n, rawFrom, err := pc.ReadFrom(buf)
			if err != nil {
				break
			}
			var from netip.AddrPort
			if ua, ok := rawFrom.(*net.UDPAddr); ok {
				if ip, ok := netip.AddrFromSlice(ua.IP); ok {
					from = netip.AddrPortFrom(ip.Unmap(), uint16(ua.Port))
				}
			}
			if detail, ok := stun.ParseBindingResponseDetail(buf[:n], tx); ok {
				if acceptFrom != nil && !acceptFrom(from) {
					continue
				}
				return detail, from, true
			}
			// Ignore stray or late replies from earlier probes until deadline.
		}
	}
	return stun.BindingDetail{}, netip.AddrPort{}, false
}

func hasDistinctOther(primary, other netip.AddrPort, allowSameIP bool) bool {
	if !other.IsValid() || !other.Addr().Is4() || other.Port() == 0 {
		return false
	}
	if other.Port() == primary.Port() {
		return false
	}
	if !allowSameIP {
		a := other.Addr().Unmap()
		if a == primary.Addr().Unmap() || a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsMulticast() {
			return false
		}
	}
	return true
}

func isDirectPublicMatch(localV4 netip.Addr, localPort uint16, mapped netip.AddrPort) bool {
	if !localV4.IsValid() || !mapped.IsValid() {
		return false
	}
	if localV4.Unmap() != mapped.Addr().Unmap() {
		return false
	}
	return localPort == 0 || localPort == mapped.Port()
}

func verdictForNAT(t NATType) HolePunchVerdict {
	switch t {
	case NATOpen, NATFullCone:
		return HolePunchDirect
	case NATRestrictedCone, NATPortRestrictedCone, NATCone:
		return HolePunchSupported
	case NATSymmetric:
		return HolePunchLimited
	case NATUDPBlocked:
		return HolePunchBlocked
	default:
		return HolePunchUnknown
	}
}

func resolveUniqueIPv4Endpoints(ctx context.Context, servers []string, limit int, allowSameIP bool) []netip.AddrPort {
	seenIP := make(map[netip.Addr]bool)
	seenEP := make(map[netip.AddrPort]bool)
	var out []netip.AddrPort
	for _, raw := range servers {
		if len(out) >= limit || ctx.Err() != nil {
			break
		}
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		var ip netip.Addr
		if parsed, err := netip.ParseAddr(host); err == nil {
			parsed = parsed.Unmap()
			if parsed.Is4() {
				ip = parsed
			}
		} else {
			rctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			ips, lerr := hostnet.Resolver().LookupNetIP(rctx, "ip4", host)
			cancel()
			if lerr == nil {
				for _, cand := range ips {
					cand = cand.Unmap()
					if cand.Is4() {
						ip = cand
						break
					}
				}
			}
		}
		if !ip.IsValid() {
			continue
		}
		ep := netip.AddrPortFrom(ip, uint16(port))
		if allowSameIP {
			if seenEP[ep] {
				continue
			}
			seenEP[ep] = true
		} else {
			if seenIP[ip] {
				continue
			}
			seenIP[ip] = true
		}
		out = append(out, ep)
	}
	return out
}

func discoverLocalAddrs(ctx context.Context, hintIPv4 netip.Addr) (localV4 netip.Addr, allV4 []netip.Addr, globalV6 netip.Addr) {
	overlay := netip.MustParsePrefix(meshOverlayCIDR)
	isUsableV4 := func(a netip.Addr) bool {
		a = a.Unmap()
		return a.IsValid() && a.Is4() && !a.IsLoopback() && !a.IsUnspecified() && !a.IsLinkLocalUnicast() && !a.IsMulticast() && !overlay.Contains(a)
	}
	isGlobalV6 := func(a netip.Addr) bool {
		a = a.Unmap()
		return a.IsValid() && a.Is6() && a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast()
	}

	// Default-route local IPv4 via non-sending UDP dial (kernel route lookup only).
	targetV4 := "223.5.5.5:53"
	if hintIPv4.IsValid() && hintIPv4.Is4() && !hintIPv4.IsLoopback() {
		targetV4 = netip.AddrPortFrom(hintIPv4, 3478).String()
	}
	if conn, err := hostnet.Dialer().DialContext(ctx, "udp4", targetV4); err == nil {
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			if ip, ok := netip.AddrFromSlice(ua.IP); ok && isUsableV4(ip) {
				localV4 = ip.Unmap()
			}
		}
		_ = conn.Close()
	}

	// Default-route global IPv6 via non-sending UDP6 dial.
	if conn, err := hostnet.Dialer().DialContext(ctx, "udp6", "[2606:4700:4700::1111]:53"); err == nil {
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			if ip, ok := netip.AddrFromSlice(ua.IP); ok && isGlobalV6(ip) {
				globalV6 = ip.Unmap()
			}
		}
		_ = conn.Close()
	}

	ifaces, err := hostnet.Interfaces()
	if err == nil {
		seen := make(map[netip.Addr]bool)
		var fallbackV4 netip.Addr
		for _, ifc := range ifaces {
			if !ifc.Up || ifc.Loopback {
				continue
			}
			virtual := isVirtualIfaceName(ifc.Name)
			for _, a := range ifc.Addrs {
				ip := a.Addr.Unmap()
				if isUsableV4(ip) {
					if !virtual && !seen[ip] {
						seen[ip] = true
						allV4 = append(allV4, ip)
					}
					if !fallbackV4.IsValid() && !virtual {
						fallbackV4 = ip
					}
				} else if !globalV6.IsValid() && !virtual && isGlobalV6(ip) {
					globalV6 = ip
				}
			}
		}
		if !localV4.IsValid() {
			localV4 = fallbackV4
		}
	}
	if localV4.IsValid() {
		found := false
		for _, ip := range allV4 {
			if ip == localV4 {
				found = true
				break
			}
		}
		if !found {
			allV4 = append([]netip.Addr{localV4}, allV4...)
		}
	}
	return localV4, allV4, globalV6
}

func isVirtualIfaceName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, pfx := range []string{
		"docker", "br-", "veth", "virbr", "vmnet", "vbox", "vethernet",
		"wsl", "tailscale", "calabi", "wg", "tun", "utun", "tap", "zt",
	} {
		if strings.HasPrefix(low, pfx) || strings.Contains(low, "wsl") || strings.Contains(low, "virtualbox") || strings.Contains(low, "vmware") {
			return true
		}
	}
	return false
}
