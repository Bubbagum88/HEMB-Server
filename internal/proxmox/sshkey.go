package proxmox

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
)

// OneTimeKey is an SSH key HEMB makes for the first setup of one guest: the public half goes into the guest when it
// is created, the private half stays in memory and a 0600 file for the ssh client, and the key is taken out of the
// guest again once the agent is paired. From then on HEMB talks to the guest only through its agent.
type OneTimeKey struct {
	Public  string // authorized_keys line
	Private []byte // OpenSSH private key file
}

// NewOneTimeKey makes an Ed25519 key in OpenSSH's formats (the standard library has the key, not the file format).
func NewOneTimeKey(comment string) (OneTimeKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return OneTimeKey{}, err
	}
	blob := sshString(nil, []byte("ssh-ed25519"))
	blob = sshString(blob, pub)

	var check [4]byte
	if _, err := rand.Read(check[:]); err != nil {
		return OneTimeKey{}, err
	}
	var sec []byte
	sec = append(sec, check[:]...)
	sec = append(sec, check[:]...)
	sec = sshString(sec, []byte("ssh-ed25519"))
	sec = sshString(sec, pub)
	sec = sshString(sec, priv) // seed followed by the public key, as OpenSSH keeps it
	sec = sshString(sec, []byte(comment))
	for i := byte(1); len(sec)%8 != 0; i++ {
		sec = append(sec, i)
	}

	var file []byte
	file = append(file, "openssh-key-v1\x00"...)
	file = sshString(file, []byte("none")) // cipher
	file = sshString(file, []byte("none")) // kdf
	file = sshString(file, nil)            // kdf options
	file = binary.BigEndian.AppendUint32(file, 1)
	file = sshString(file, blob)
	file = sshString(file, sec)

	return OneTimeKey{
		Public:  "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob) + " " + comment,
		Private: pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: file}),
	}, nil
}

func sshString(b, s []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
	return append(b, s...)
}
