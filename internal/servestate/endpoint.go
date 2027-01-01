package servestate

import (
	"fmt"

	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tlsfile"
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
// at (modelmode.DialAddr).
func DialAddr(listen string) string { return modelmode.DialAddr(listen) }

// DialURL is the plain-http url of DialAddr.
func DialURL(listen string) string { return "http://" + DialAddr(listen) }

// DialURLTLS is the https url of DialAddr.
func DialURLTLS(listen string) string { return "https://" + DialAddr(listen) }

// PidAlive reports whether pid is a running process (modelmode.PidAlive).
func PidAlive(pid int) bool { return modelmode.PidAlive(pid) }
