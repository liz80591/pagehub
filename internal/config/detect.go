package config

import (
	"errors"
	"net"
	"sync"
	"time"
)

// ErrLoopbackOnly means no private IPv4 address was found; URLs will use
// 127.0.0.1 and are not shareable on the intranet.
var ErrLoopbackOnly = errors.New("no private IPv4 address found; using 127.0.0.1 (set --public-host)")

// Detector finds the intranet IPv4 address used in shareable URLs (design §19).
type Detector struct {
	RouteProbe     func() (net.IP, error)
	InterfaceAddrs func() ([]net.Addr, error)
}

// DefaultDetector uses a UDP "connect" to learn the OS-chosen source address
// (no packet is sent) and falls back to enumerating interfaces.
func DefaultDetector() Detector {
	return Detector{
		RouteProbe: func() (net.IP, error) {
			c, err := net.Dial("udp4", "10.255.255.255:9")
			if err != nil {
				return nil, err
			}
			defer c.Close()
			return c.LocalAddr().(*net.UDPAddr).IP, nil
		},
		InterfaceAddrs: net.InterfaceAddrs,
	}
}

func usable(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && !ip4.IsLoopback() && ip4.IsPrivate()
}

// Detect returns the chosen IPv4. When the route probe gives no usable answer
// and several private addresses exist, it returns the first and lists all of
// them in candidates so the caller can warn. With none, it returns 127.0.0.1
// and ErrLoopbackOnly.
func (d Detector) Detect() (net.IP, []net.IP, error) {
	if d.RouteProbe != nil {
		if ip, err := d.RouteProbe(); err == nil && usable(ip) {
			return ip.To4(), nil, nil
		}
	}
	var found []net.IP
	if d.InterfaceAddrs != nil {
		as, _ := d.InterfaceAddrs()
		for _, a := range as {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if usable(ip) {
				found = append(found, ip.To4())
			}
		}
	}
	switch len(found) {
	case 0:
		return net.IPv4(127, 0, 0, 1).To4(), nil, ErrLoopbackOnly
	case 1:
		return found[0], nil, nil
	default:
		return found[0], found, nil
	}
}

// HostResolver returns the host for generated URLs: the override if set,
// otherwise the detected IPv4, cached for TTL (default 30s).
type HostResolver struct {
	Override string
	Detector Detector
	Now      func() time.Time
	TTL      time.Duration

	mu      sync.Mutex
	host    string
	expires time.Time
}

func (r *HostResolver) Host() string {
	if r.Override != "" {
		return r.Override
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	ttl := r.TTL
	if ttl == 0 {
		ttl = 30 * time.Second
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t := now()
	if r.host != "" && t.Before(r.expires) {
		return r.host
	}
	ip, _, _ := r.Detector.Detect()
	r.host = ip.String()
	r.expires = t.Add(ttl)
	return r.host
}
