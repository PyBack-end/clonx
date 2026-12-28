package mirror

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// ErrPrivateAddress is returned when PublicOnly blocks a connection.
var ErrPrivateAddress = errors.New("address is not on the public internet")

// carrierNAT is shared address space, which some clouds use for internal services.
var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

func isPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !carrierNAT.Contains(ip)
}

// publicDial checks the resolved address of every connection, so redirects and
// DNS names that point at internal hosts are blocked too.
func publicDial() func(context.Context, string, string) (net.Conn, error) {
	d := &net.Dialer{
		Timeout: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !isPublic(ap.Addr()) {
				return ErrPrivateAddress
			}
			return nil
		},
	}
	return d.DialContext
}

// CheckPublicHost reports an error if host resolves to a non-public address.
func CheckPublicHost(ctx context.Context, host string) error {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if !isPublic(ip) {
			return ErrPrivateAddress
		}
	}
	return nil
}

// FolderName turns a hostname or user-supplied name into one safe path element.
func FolderName(name string) (string, error) {
	name = strings.NewReplacer(":", "_", "/", "_", `\`, "_").Replace(strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." {
		return "", errors.New("invalid output folder name")
	}
	return name, nil
}
