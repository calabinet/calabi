package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/calabinet/calabi/apps/calabi-edge/internal/session"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// endpointRegistry asks a self-hosted coordinator about the devices signed in
// here (meshproto.EndpointCheckPath), and hears from it when to ask again.
//
// The signed grant is what lets a device publish; this only shortens the wait
// when one is revoked. So a coordinator that is away, broken or misconfigured
// costs nobody their endpoints: only a verdict it actually gave is a refusal.
type endpointRegistry struct {
	logger    *slog.Logger
	http      *http.Client
	url       string
	tokenFile string
	changes   meshproto.EndpointChanges

	mu       sync.Mutex
	queue    []*queuedCheck
	down     bool // the last exchange failed; logged once each way
	retrying bool
	// enforced is what the coordinator last said (EndpointVerdicts.Enforced), in
	// the answer to request number enforcedAt; asked counts them.
	enforced          bool
	asked, enforcedAt uint64
}

type queuedCheck struct {
	q    meshproto.EndpointCheck
	done chan error
}

const (
	// checkTimeout bounds one device's sign-in or domain claim, which wait on it.
	checkTimeout = 3 * time.Second
	// recheckTimeout bounds a batch, which nobody waits on.
	recheckTimeout = 10 * time.Second
	// recheckWindow gathers the sessions one change wakes into one request.
	recheckWindow = 20 * time.Millisecond
	// recheckEvery is the backstop for a change nobody told this edge about.
	recheckEvery = time.Minute
	// recheckRetry is how soon a recheck that got no answer is tried again.
	recheckRetry = 10 * time.Second
	watchRetry   = 3 * time.Second
)

// registryHTTP is the client for the coordinator. pin, when set, is the
// fingerprint of the certificate it must show, which then needs no CA: the one
// `calabi-coord fingerprint` prints.
func registryHTTP(pin string) (*http.Client, error) {
	t := &http.Transport{IdleConnTimeout: time.Minute}
	if pin != "" {
		want, err := meshproto.ParseCertPin(pin)
		if err != nil {
			return nil, fmt.Errorf("CALABI_EDGE_REGISTRY_PIN: %w", err)
		}
		t.TLSClientConfig = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // VerifyConnection below takes its place
			VerifyConnection: func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 || meshproto.CertPin(cs.PeerCertificates[0]) != want {
					return errors.New("the coordinator's certificate does not match CALABI_EDGE_REGISTRY_PIN")
				}
				return nil
			},
		}
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func registryURL(base string) (string, error) {
	if base == "" {
		base = "http://127.0.0.1:9500"
	}
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" ||
		!(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return "", errors.New("CALABI_EDGE_REGISTRY_URL needs an HTTPS origin or HTTP loopback")
	}
	u.Path = meshproto.EndpointCheckPath
	return u.String(), nil
}

// newEndpointRegistry returns nil when no credential is configured: the edge
// then goes by the signed grants alone, as an installation that has only
// updated its images does.
func newEndpointRegistry(logger *slog.Logger, base, tokenFile, pin string) (*endpointRegistry, error) {
	if tokenFile == "" {
		logger.Warn("CALABI_EDGE_REGISTRY_TOKEN_FILE is not set: a device you disable or delete keeps its endpoints here until its grant runs out, " +
			"up to 10 minutes; set it on this edge, and CALABI_COORD_EDGE_TOKEN_FILE on the coordinator, to end them at once")
		return nil, nil
	}
	u, err := registryURL(base)
	if err != nil {
		return nil, err
	}
	if pin != "" && !strings.HasPrefix(u, "https:") {
		return nil, errors.New("CALABI_EDGE_REGISTRY_PIN is for an https CALABI_EDGE_REGISTRY_URL")
	}
	client, err := registryHTTP(pin)
	if err != nil {
		return nil, err
	}
	return &endpointRegistry{logger: logger, http: client, url: u, tokenFile: tokenFile}, nil
}

func (g coordGrants) EndpointUpdates() <-chan struct{} {
	if g.registry == nil {
		return nil
	}
	return g.registry.changes.Subscribe()
}

func (g coordGrants) CheckEndpoint(ctx context.Context, q meshproto.EndpointCheck) error {
	if g.registry == nil {
		return session.ErrRegistryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	return g.registry.ask(ctx, []meshproto.EndpointCheck{g.named(q)})[0]
}

func (g coordGrants) RecheckEndpoint(ctx context.Context, q meshproto.EndpointCheck) error {
	if g.registry == nil {
		return session.ErrRegistryUnavailable
	}
	err := g.registry.recheck(ctx, g.named(q))
	var lost *session.NamesLostError
	if errors.As(err, &lost) {
		ours := &session.NamesLostError{Names: make([]string, len(lost.Names))}
		for i, name := range lost.Names {
			ours.Names[i] = g.localName(name)
		}
		return ours
	}
	return err
}

func (g coordGrants) NamesEnforced() bool {
	if g.registry == nil {
		return false
	}
	g.registry.mu.Lock()
	defer g.registry.mu.Unlock()
	return g.registry.enforced
}

// named writes out the port names in q ("tcp:7001") with this edge's host, the
// way the coordinator knows them; localName is the way back.
func (g coordGrants) named(q meshproto.EndpointCheck) meshproto.EndpointCheck {
	full := func(n meshproto.EndpointName) meshproto.EndpointName {
		if proto, port, _ := strings.Cut(n.Name, ":"); proto == "tcp" || proto == "udp" {
			n.Name = proto + "://" + net.JoinHostPort(strings.Trim(g.host, "[]"), port)
		}
		return n
	}
	if q.Claim != nil {
		c := full(*q.Claim)
		q.Claim = &c
	}
	names := make([]meshproto.EndpointName, len(q.Names))
	for i, n := range q.Names {
		names[i] = full(n)
	}
	q.Names = names
	return q
}

func (g coordGrants) localName(name string) string {
	if proto, rest, ok := strings.Cut(name, "://"); ok {
		return proto + rest[strings.LastIndex(rest, ":"):]
	}
	return name
}

// run follows the coordinator's changes, and wakes the sessions here for each
// one and, spread out so that many edges do not ask together, every minute.
func (r *endpointRegistry) run(ctx context.Context) {
	go func() {
		for {
			every := recheckEvery - recheckEvery/10 + rand.N(recheckEvery/5)
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
				r.changes.Notify()
			}
		}
	}()
	version := ""
	for ctx.Err() == nil {
		next, changed, err := r.watch(ctx, version)
		if ctx.Err() != nil {
			return
		}
		r.report(err)
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(watchRetry):
			}
			continue
		}
		version = next
		if changed {
			r.changes.Notify()
		}
	}
}

// watch waits for a change after version since.
func (r *endpointRegistry) watch(ctx context.Context, since string) (version string, changed bool, err error) {
	resp, err := r.post(ctx, "?watch=1&since="+url.QueryEscape(since), nil)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	version = resp.Header.Get(meshproto.EndpointVersionHeader)
	if version == "" || resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
		return "", false, answerError(resp)
	}
	return version, resp.StatusCode == http.StatusNoContent, nil
}

// recheck asks about q together with whoever else asks within recheckWindow.
func (r *endpointRegistry) recheck(ctx context.Context, q meshproto.EndpointCheck) error {
	c := &queuedCheck{q: q, done: make(chan error, 1)}
	r.mu.Lock()
	r.queue = append(r.queue, c)
	if len(r.queue) == 1 {
		time.AfterFunc(recheckWindow, r.flush)
	}
	r.mu.Unlock()
	select {
	case err := <-c.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *endpointRegistry) flush() {
	r.mu.Lock()
	queue := r.queue
	r.queue = nil
	r.mu.Unlock()
	for len(queue) > 0 {
		batch := queue[:min(len(queue), meshproto.MaxEndpointChecks)]
		queue = queue[len(batch):]
		checks := make([]meshproto.EndpointCheck, len(batch))
		for i, c := range batch {
			checks[i] = c.q
		}
		ctx, cancel := context.WithTimeout(context.Background(), recheckTimeout)
		answers := r.ask(ctx, checks)
		cancel()
		unanswered := false
		for i, c := range batch {
			unanswered = unanswered || errors.Is(answers[i], session.ErrRegistryUnavailable)
			c.done <- answers[i]
		}
		if unanswered {
			r.retrySoon()
		}
	}
}

// retrySoon wakes the sessions again shortly: what woke them may have been a
// revocation, and they did not get to hear it.
func (r *endpointRegistry) retrySoon() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.retrying {
		return
	}
	r.retrying = true
	time.AfterFunc(recheckRetry, func() {
		r.mu.Lock()
		r.retrying = false
		r.mu.Unlock()
		r.changes.Notify()
	})
}

// ask returns one answer for each check: nil, a refusal, or
// session.ErrRegistryUnavailable.
func (r *endpointRegistry) ask(ctx context.Context, checks []meshproto.EndpointCheck) []error {
	out := make([]error, len(checks))
	answer, err := r.verdicts(ctx, checks)
	r.report(err)
	for i := range out {
		if err != nil {
			out[i] = fmt.Errorf("%w: %v", session.ErrRegistryUnavailable, err)
			continue
		}
		switch answer.Verdicts[i] {
		case meshproto.EndpointAllowed:
		case meshproto.EndpointDenied:
			out[i] = session.ErrPublishDenied
		case meshproto.EndpointDomainReserved:
			out[i] = session.ErrDomainReserved
			if lost := answer.Lost[i]; len(lost) > 0 {
				out[i] = &session.NamesLostError{Names: lost}
			}
		default:
			out[i] = fmt.Errorf("%w: the coordinator could not check", session.ErrRegistryUnavailable)
		}
	}
	return out
}

func (r *endpointRegistry) verdicts(ctx context.Context, checks []meshproto.EndpointCheck) (out meshproto.EndpointVerdicts, err error) {
	body, err := json.Marshal(meshproto.EndpointChecks{Checks: checks})
	if err != nil {
		return out, err
	}
	r.mu.Lock()
	r.asked++
	n := r.asked
	r.mu.Unlock()
	resp, err := r.post(ctx, "", body)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, answerError(resp)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || len(out.Verdicts) != len(checks) {
		return out, errors.New("unreadable answer")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Not from an answer overtaken by that to a later request.
	if out.Enforced != nil && n > r.enforcedAt {
		r.enforced, r.enforcedAt = *out.Enforced, n
	}
	return out, nil
}

func (r *endpointRegistry) post(ctx context.Context, query string, body []byte) (*http.Response, error) {
	// Read each time: the coordinator may make it after this edge started.
	raw, err := os.ReadFile(r.tokenFile)
	if err != nil {
		return nil, fmt.Errorf("read the edge credential: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if len(token) < 32 {
		return nil, errors.New("the edge credential is too short")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url+query, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	return r.http.Do(req)
}

func answerError(resp *http.Response) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errors.New("the coordinator does not accept this edge's credential")
	case http.StatusNotFound:
		return errors.New("the coordinator does not serve this (is CALABI_COORD_EDGE_TOKEN_FILE set there?)")
	}
	return fmt.Errorf("unexpected answer: %s", resp.Status)
}

// report logs losing the coordinator, and getting it back, once each.
func (r *endpointRegistry) report(err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	r.mu.Lock()
	was := r.down
	r.down = err != nil
	r.mu.Unlock()
	switch {
	case err != nil && !was:
		r.logger.Warn("cannot ask the coordinator about devices; endpoints stay up until their grants run out", "err", err)
	case err == nil && was:
		r.logger.Info("the coordinator answers about devices again")
	}
}
