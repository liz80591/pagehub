package config

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

func addrs(cidrs ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		var out []net.Addr
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				return nil, err
			}
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
}

func probe(ip string, err error) func() (net.IP, error) {
	return func() (net.IP, error) { return net.ParseIP(ip), err }
}

func TestDetectPrefersRouteProbe(t *testing.T) {
	d := Detector{RouteProbe: probe("10.0.207.166", nil), InterfaceAddrs: addrs("192.168.1.5/24", "10.0.207.166/24")}
	ip, cands, err := d.Detect()
	if err != nil || ip.String() != "10.0.207.166" || len(cands) != 0 {
		t.Fatal(ip, cands, err)
	}
}

func TestDetectFallsBackToSingleInterface(t *testing.T) {
	d := Detector{RouteProbe: probe("", errors.New("no route")), InterfaceAddrs: addrs("127.0.0.1/8", "192.168.1.5/24", "8.8.8.8/32", "fe80::1/64")}
	ip, cands, err := d.Detect()
	if err != nil || ip.String() != "192.168.1.5" || len(cands) != 0 {
		t.Fatal(ip, cands, err)
	}
}

func TestDetectIgnoresPublicRouteProbeAndReportsCandidates(t *testing.T) {
	d := Detector{RouteProbe: probe("8.8.8.8", nil), InterfaceAddrs: addrs("192.168.1.5/24", "10.0.0.8/24")}
	ip, cands, err := d.Detect()
	if err != nil || ip.String() != "192.168.1.5" || len(cands) != 2 {
		t.Fatal(ip, cands, err)
	}
}

func TestDetectLoopbackOnly(t *testing.T) {
	d := Detector{RouteProbe: probe("", errors.New("x")), InterfaceAddrs: addrs("127.0.0.1/8")}
	ip, _, err := d.Detect()
	if !errors.Is(err, ErrLoopbackOnly) || ip.String() != "127.0.0.1" {
		t.Fatal(ip, err)
	}
}

func TestHostResolverOverrideAndCache(t *testing.T) {
	calls := 0
	now := time.Unix(0, 0)
	r := &HostResolver{
		Detector: Detector{RouteProbe: func() (net.IP, error) { calls++; return net.ParseIP("10.0.0.8"), nil }, InterfaceAddrs: addrs()},
		Now:      func() time.Time { return now },
		TTL:      30 * time.Second,
	}
	if h := r.Host(); h != "10.0.0.8" {
		t.Fatal(h)
	}
	r.Host()
	if calls != 1 {
		t.Fatalf("cached: calls=%d", calls)
	}
	now = now.Add(31 * time.Second)
	r.Host()
	if calls != 2 {
		t.Fatalf("expired: calls=%d", calls)
	}
	if (&HostResolver{Override: "pc-01"}).Host() != "pc-01" {
		t.Fatal("override")
	}
}

func TestHostResolverConcurrent(t *testing.T) {
	r := &HostResolver{Detector: Detector{RouteProbe: probe("10.0.0.8", nil), InterfaceAddrs: addrs()}}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = r.Host() }()
	}
	wg.Wait()
}
