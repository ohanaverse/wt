package servestate

import (
	"errors"
	"fmt"
	"net"
	"syscall"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tlsfile"
)

// Endpoint is where a host command reaches the server r describes, carrying
// token: the plain-http url of DialURL, or, when the record names a TLSCert,
// the https url of DialURLTLS trusting exactly that certificate file,
// verified as the name a loopback dial uses (tlsfile.DialName) at the
// record's start time (serve validated the certificate when it started and
// serves it until restarted, so one that expired since still lets host
// commands reach it). A certificate that cannot be parsed is an error that
// names the record, never the token.
func (r Record) Endpoint(token string) (modelping.Endpoint, error) {
	ep := modelping.Endpoint{URL: DialURL(r.Listen), Token: token}
	if r.TLSCert == "" {
		return ep, nil
	}
	leaf, err := tlsfile.LeafOf(r.TLSCert)
	if err != nil {
		return modelping.Endpoint{}, fmt.Errorf("the model server's certificate named in its runtime record: %w", err)
	}
	ep.URL, ep.CAFile, ep.ServerName = DialURLTLS(r.Listen), r.TLSCert, tlsfile.DialName(leaf)
	ep.VerifyAt = r.Started
	return ep, nil
}

// DialAddr is the host:port a host command reaches a server bound to listen
// at: loopback when its host is unspecified (0.0.0.0, [::]), else listen
// itself.
func DialAddr(listen string) string {
	if host, port, err := net.SplitHostPort(listen); err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			return "127.0.0.1:" + port
		}
	}
	return listen
}

// DialURL is the plain-http url of DialAddr.
func DialURL(listen string) string { return "http://" + DialAddr(listen) }

// DialURLTLS is the https url of DialAddr.
func DialURLTLS(listen string) string { return "https://" + DialAddr(listen) }

// PidAlive reports whether pid is a running process (EPERM means alive).
func PidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
