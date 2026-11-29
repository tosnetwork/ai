package signerapi

import (
	"bytes"
	"encoding/binary"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/tosutils-go/tl"
)

// TL schemas of the two native DHT objects the Endpoint key signs when it
// publishes a locator (directory.TOSDHT through the DHT client's signer
// path). A boxed TL object starts with its constructor ID, the CRC-32 of its
// schema, little-endian.
const (
	dhtKeyDescriptionSchema = "dht.keyDescription key:dht.key id:PublicKey update_rule:dht.UpdateRule signature:bytes = dht.KeyDescription"
	dhtValueSchema          = "dht.value key:dht.keyDescription value:bytes ttl:int signature:bytes = dht.Value"
)

// EndpointSigningDomains returns the preimage prefixes of everything the
// Messaging Endpoint key signs, taken from the signing call sites:
//
//   - the Contact Descriptor and its DHT locator (pkg/directory);
//   - the native DHT key description and value carrying that locator;
//   - device prekey bundles (pkg/e2ee);
//   - HTTPS delivery acks (pkg/directhttps);
//   - relay delivery and room acks (pkg/relayframe);
//   - MLS device and leaf credentials and room membership authorizations
//     (pkg/daemon's room operator over pkg/group and pkg/room);
//   - attachment capability grants (pkg/attachments).
//
// A message the server signs must start with one of them and carry a payload
// after it. Nothing else the Endpoint key could be asked to sign has a use.
func EndpointSigningDomains() [][]byte {
	domains := [][]byte{
		[]byte(canon.DomainContactDescriptor),
		[]byte(canon.DomainDHTLocator),
		[]byte(canon.DomainPrekeyBundle),
		[]byte(canon.DomainHTTPSDeliveryAck),
		[]byte(canon.DomainRelayDeliveryAck),
		[]byte(canon.DomainRelayRoomAck),
		[]byte(canon.DomainMLSDeviceCredential),
		[]byte(canon.DomainMLSLeafCredential),
		[]byte(canon.DomainRoomMembershipAuthorization),
		[]byte(canon.DomainAttachmentCapabilityGrant),
	}
	for _, schema := range []string{dhtKeyDescriptionSchema, dhtValueSchema} {
		id := make([]byte, 4)
		binary.LittleEndian.PutUint32(id, tl.CRC(schema))
		domains = append(domains, id)
	}
	return domains
}

// allowedEndpointMessage reports whether message is a domain-separated
// preimage of one of the Endpoint key's purposes.
func allowedEndpointMessage(message []byte) bool {
	for _, domain := range EndpointSigningDomains() {
		if len(message) > len(domain) && bytes.HasPrefix(message, domain) {
			return true
		}
	}
	return false
}
