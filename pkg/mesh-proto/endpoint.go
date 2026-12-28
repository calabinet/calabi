package meshproto

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync"
)

// The authenticated edge-to-coordinator channel of a self-hosted server: an
// edge asks about the devices signed in to it, and is told when to ask again.
//
//	POST EndpointCheckPath               EndpointChecks -> EndpointVerdicts
//	POST EndpointCheckPath?watch=1&since=V  waits: 204 changed since V, 304 not;
//	                                     EndpointVersionHeader is the new V
//
// A verdict is only ever read out of a 200 body. Any other answer — a proxy's
// 403, a wrong token, an old coordinator — says nothing about a device, and must
// not be taken for a refusal.

const (
	EndpointCheckPath     = "/internal/edge/authorize"
	EndpointVersionHeader = "X-Calabi-Endpoint-Version"
	// MaxEndpointChecks is how many checks one request carries.
	MaxEndpointChecks = 200
)

// EndpointCheck asks whether a device may publish. Claim is a name it wants to
// open an endpoint under, Names are those it is on now; the coordinator looks at
// them only while it enforces who a name belongs to.
type EndpointCheck struct {
	Meshnet int64
	Node    NodeKey
	Claim   *EndpointName
	Names   []EndpointName
}

// EndpointName is what visitors reach an endpoint by: a domain, or
// "tcp://host:port" and "udp://host:port" with the edge's public host.
type EndpointName struct {
	Name string
	// Auto: the edge picked it, the device did not ask for it.
	Auto bool
}

type EndpointChecks struct{ Checks []EndpointCheck }

// EndpointVerdicts answers EndpointChecks, in the same order.
type EndpointVerdicts struct {
	Verdicts []EndpointVerdict
	// Lost has, for a check answered EndpointDomainReserved, which of its Names
	// are not the device's. Absent when that is about its Claim.
	Lost map[int][]string `json:",omitempty"`
	// Enforced is whether the coordinator enforces who a name belongs to, now:
	// a grant signed before that changed still says otherwise. Nil: not known.
	Enforced *bool `json:",omitempty"`
}

type EndpointVerdict string

const (
	EndpointAllowed EndpointVerdict = "allowed"
	// EndpointDenied: the coordinator decided this device may not publish.
	EndpointDenied EndpointVerdict = "denied"
	// EndpointDomainReserved: a name asked about is not this device's to use.
	EndpointDomainReserved EndpointVerdict = "domain_reserved"
	// EndpointUnknown: the coordinator could not find out (its database, say).
	EndpointUnknown EndpointVerdict = "unknown"
)

// EndpointChanges wakes whoever waits for a change in who may publish. The
// version lets a waiter that was away — between two long polls, or across a
// coordinator restart — learn that it missed one.
type EndpointChanges struct {
	mu    sync.Mutex
	ch    chan struct{}
	epoch string
	n     uint64
}

func (v *EndpointChanges) Subscribe() <-chan struct{} {
	ch, _ := v.Watch()
	return ch
}

// Watch returns a channel closed at the next change, and the version it is the
// next change after.
func (v *EndpointChanges) Watch() (<-chan struct{}, string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.ch == nil {
		v.ch = make(chan struct{})
	}
	if v.epoch == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		v.epoch = hex.EncodeToString(b[:])
	}
	return v.ch, v.epoch + "-" + strconv.FormatUint(v.n, 10)
}

func (v *EndpointChanges) Notify() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.n++
	if v.ch != nil {
		close(v.ch)
		v.ch = nil
	}
}
