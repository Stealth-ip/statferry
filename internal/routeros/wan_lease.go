package routeros

import (
	"net/netip"

	"statferry/internal/iptoasn"
	"statferry/internal/telemetry"
)

func (s session) wanLease(source string) netip.Prefix {
	if err := writeSentence(s.conn, "/ip/dhcp-client/print",
		"=.proplist=interface,status,disabled,address", "?interface="+source); err != nil {
		return netip.Prefix{}
	}
	var lease netip.Prefix
	matches := 0
	err := s.readRows(func(fields map[string]string) {
		if fields["interface"] != source || fields["status"] != "bound" || (fields["disabled"] != "false" && fields["disabled"] != "no") {
			return
		}
		matches++
		prefix, err := netip.ParsePrefix(fields["address"])
		if err == nil && prefix.Addr().Is4() && prefix.Addr().IsGlobalUnicast() {
			lease = prefix
		}
	})
	if err != nil || matches != 1 {
		return netip.Prefix{}
	}
	return lease
}

// The caller supplies the unique active default-route interface. The address
// stays local unless reporting was separately enabled for this interface.
func (s session) observeWANOperator(interfaces []telemetry.Interface, source string, leaseAlreadyRead bool, db *iptoasn.Database) {
	for i := range interfaces {
		iface := &interfaces[i]
		if iface.Name != source || iface.LinkState != telemetry.LinkUp {
			continue
		}
		lease := iface.WANLease
		if !leaseAlreadyRead {
			lease = s.wanLease(source)
		}
		operator := db.Lookup(lease.Addr())
		iface.WANOperator = telemetry.WANOperator{ASN: operator.ASN, ASDescription: operator.Description}
		return
	}
}
