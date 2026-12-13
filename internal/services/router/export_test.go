package router

import (
	"net/http"
	"time"

	"h3terraform/internal/common"
)

// FakeOVN exposes the fake routers API to the provider-level tests (router_test).
type FakeOVN struct{ f *fakeOVN }

func NewFakeOVN() *FakeOVN               { return &FakeOVN{f: newFakeOVN()} }
func (x *FakeOVN) Handler() http.Handler { return x.f }

// Router returns a copy of a stored router, nil when absent.
func (x *FakeOVN) Router(id string) *Router {
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	rt := x.f.routers[id]
	if rt == nil {
		return nil
	}
	c := *rt
	return &c
}

// Count is the number of routers.
func (x *FakeOVN) Count() int {
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	return len(x.f.routers)
}

// PSK returns the pre-shared key the API received for a tunnel.
func (x *FakeOVN) PSK(vpnID string) string {
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	return x.f.psk[vpnID]
}

// BGPPassword returns the password the API received for a peer.
func (x *FakeOVN) BGPPassword(id string) string {
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	return x.f.bgpPw[id]
}

// Mutate changes a stored router behind Terraform's back.
func (x *FakeOVN) Mutate(id string, fn func(*Router)) {
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	fn(x.f.routers[id])
}

// Disable answers every routers call with 404 ROUTERS_DISABLED.
func (x *FakeOVN) Disable() {
	x.f.mu.Lock()
	defer x.f.mu.Unlock()
	x.f.disabled = true
}

const TestProject = project

// FastPoll shortens the readiness polling.
func FastPoll() { common.PollInterval = time.Millisecond }
