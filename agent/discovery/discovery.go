// Package discovery advertises the agent on the local network via mDNS/Bonjour
// so the iPhone app can find it without manual IP entry.
//
// On macOS, registering through the system Bonjour daemon (which brutella/dnssd
// does) is far more reliable than running a second in-process mDNS responder,
// which conflicts with the OS-owned mDNSResponder on port 5353.
package discovery

import (
	"context"

	"github.com/brutella/dnssd"
)

// ServiceType is the Bonjour service the iOS app browses for.
const ServiceType = "_termctl._tcp"

// Advertiser wraps a running mDNS registration.
type Advertiser struct {
	cancel context.CancelFunc
}

// Advertise registers this agent on the LAN. instance is the display name
// (usually the hostname); fingerprint is the TLS cert fingerprint for pinning.
func Advertise(instance string, port int, fingerprint, osName string) (*Advertiser, error) {
	cfg := dnssd.Config{
		Name:   instance,
		Type:   ServiceType,
		Domain: "local",
		Port:   port,
		Text: map[string]string{
			"version": "1",
			"os":      osName,
			"fp":      fingerprint,
		},
	}
	service, err := dnssd.NewService(cfg)
	if err != nil {
		return nil, err
	}
	responder, err := dnssd.NewResponder()
	if err != nil {
		return nil, err
	}
	if _, err := responder.Add(service); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = responder.Respond(ctx) }()
	return &Advertiser{cancel: cancel}, nil
}

// Shutdown stops advertising.
func (a *Advertiser) Shutdown() {
	if a.cancel != nil {
		a.cancel()
	}
}
