package main

import (
	"net/http"
	"testing"
)

func TestIsLANAddr(t *testing.T) {
	allow := []string{"127.0.0.1:1234", "192.168.1.5:1234", "10.0.0.2:1234", "172.16.0.9:1234", "[::1]:1234", "[fe80::1]:1234", "[fd00::1]:1234"}
	for _, a := range allow {
		if !isLANAddr(a) {
			t.Errorf("expected LAN allowed: %s", a)
		}
	}
	deny := []string{"8.8.8.8:1234", "1.2.3.4:1234", "[2606:4700:4700::1111]:1234", "not-an-ip:1234"}
	for _, a := range deny {
		if isLANAddr(a) {
			t.Errorf("expected public denied: %s", a)
		}
	}
}

func TestAgentKeyHash(t *testing.T) {
	k := newAgentKey()
	if len(k) < 40 || hashAgentKey(k) == k || hashAgentKey(k) != hashAgentKey(k) {
		t.Fatal("key generation/hash broken")
	}
}

func TestLoopbackTrust(t *testing.T) {
	cfg = defaultConfig()
	req := func(addr string) *http.Request {
		r, _ := http.NewRequest("POST", "/mcp", nil)
		r.RemoteAddr = addr
		return r
	}
	t.Setenv("OW_TRUST_LOOPBACK", "0")
	if agentAuthed(req("127.0.0.1:1234")) {
		t.Fatal("loopback must not bypass key when trust is off")
	}
	t.Setenv("OW_TRUST_LOOPBACK", "1")
	if !agentAuthed(req("127.0.0.1:1234")) || !agentAuthed(req("[::1]:1234")) {
		t.Fatal("loopback should bypass key when trust is on")
	}
	if agentAuthed(req("192.168.1.5:1234")) || agentAuthed(req("8.8.8.8:1234")) {
		t.Fatal("non-loopback must still need the key")
	}
}
