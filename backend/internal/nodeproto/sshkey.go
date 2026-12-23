package nodeproto

import (
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

var (
	sshKeyTypes = []string{
		ssh.KeyAlgoED25519, ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256,
	}
	sshCommentBad = regexp.MustCompile(`[^A-Za-z0-9@._+ -]+`)
	// SSHUserRe is a user name of the server.
	SSHUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
)

// ParseSSHKey reads one line of a .pub file. It returns the line for
// authorized_keys (without options, the comment cut down to plain letters)
// and the fingerprint as ssh-keygen -l prints it.
func ParseSSHKey(text string) (line, fingerprint string, err error) {
	text = strings.TrimSpace(text)
	switch {
	case strings.Contains(text, "PRIVATE KEY"):
		return "", "", errors.New("это приватный ключ, его нельзя никому передавать: нужен публичный, из файла .pub")
	case text == "" || len(text) > 16<<10:
		return "", "", errors.New("вставьте публичный ключ SSH, одну строку из файла .pub")
	case strings.ContainsAny(text, "\r\n"):
		return "", "", errors.New("нужен один ключ, одной строкой")
	}
	key, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(text))
	if err != nil || len(options) > 0 {
		return "", "", errors.New("не похоже на публичный ключ SSH: строка начинается с ssh-ed25519, ssh-rsa или ecdsa-sha2")
	}
	if !slices.Contains(sshKeyTypes, key.Type()) {
		return "", "", errors.New("ключи " + key.Type() + " устарели: создайте новый командой ssh-keygen -t ed25519")
	}
	if ck, ok := key.(ssh.CryptoPublicKey); ok {
		if r, ok := ck.CryptoPublicKey().(*rsa.PublicKey); ok && r.N.BitLen() < 2048 {
			return "", "", errors.New("ключ RSA короче 2048 бит: создайте новый командой ssh-keygen -t ed25519")
		}
	}
	line = key.Type() + " " + base64.StdEncoding.EncodeToString(key.Marshal())
	comment = strings.TrimSpace(sshCommentBad.ReplaceAllString(comment, ""))
	if len(comment) > 80 {
		comment = strings.TrimSpace(comment[:80])
	}
	if comment != "" {
		line += " " + comment
	}
	return line, ssh.FingerprintSHA256(key), nil
}
