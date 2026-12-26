package nodeproto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// An agent on the panel's own server talks to the panel directly, past the
// reverse proxy. Before its token goes to an address on this machine, what
// answers there has to prove that it is the panel: it knows the hash of the
// token. The token itself is not asked for.
const (
	PathNear = "/agent/v1/near"
	// PathAddress is called now and then through the public address: only so
	// does the panel see where the node comes from.
	PathAddress = "/agent/v1/address"
)

type NearRequest struct {
	Node  string `json:"node"`
	Nonce string `json:"nonce"`
}

type NearResponse struct {
	Proof string `json:"proof"`
}

// SecretHash is what the panel keeps of a token.
func SecretHash(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

// NearProof answers a nonce of the agent of a node.
func NearProof(tokenHash, node, nonce string) string {
	m := hmac.New(sha256.New, []byte(tokenHash))
	m.Write([]byte("mrsmith near\n" + node + "\n" + nonce))
	return hex.EncodeToString(m.Sum(nil))
}
