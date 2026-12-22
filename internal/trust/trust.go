// Package trust is how a machine and its gateway know each other. The join key holds two things: a secret that lets a
// machine in, and the fingerprint of the gateway it is from. So the agent can tell its gateway from anything else that
// answers at the same address, on the first contact too, and without a certificate from anyone.
package trust

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// protocol is what an agent asks for when it connects, so a gateway with a certificate for browsers shows the agent its
// own instead.
const protocol = "inferyard/1"

// Identity is a gateway's own certificate, made once.
type Identity struct {
	Certificate tls.Certificate
	Print       string
}

func printOf(c *x509.Certificate) string {
	sum := sha256.Sum256(c.RawSubjectPublicKeyInfo)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// Load reads the identity kept in dir, or makes one.
func Load(dir string) (Identity, error) {
	path := filepath.Join(dir, "identity.pem")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if data, err = fresh(); err == nil {
			err = os.WriteFile(path, data, 0o600)
		}
	}
	if err != nil {
		return Identity{}, err
	}
	c, err := tls.X509KeyPair(data, data)
	if err != nil {
		return Identity{}, errors.New(path + " can't be read: " + err.Error())
	}
	return Identity{c, printOf(c.Leaf)}, nil
}

func fresh() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	number, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	about := &x509.Certificate{SerialNumber: number, Subject: pkix.Name{CommonName: "Inferyard gateway"}, DNSNames: []string{"inferyard"},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(30, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, about, about, key.Public(), key)
	if err != nil {
		return nil, err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})...), nil
}

// IsAgent says whether whoever is connecting is an agent, which wants to see the gateway's own certificate.
func IsAgent(hello *tls.ClientHelloInfo) bool {
	return slices.Contains(hello.SupportedProtos, protocol)
}

// JoinKey puts a secret and a gateway's fingerprint together. Split takes them apart again.
func JoinKey(secret, print string) string { return secret + "." + print }

func Split(key string) (secret, print string, err error) {
	secret, print, _ = strings.Cut(strings.TrimSpace(key), ".")
	if sum, err := base64.RawURLEncoding.DecodeString(print); err != nil || len(sum) != sha256.Size || secret == "" {
		return "", "", errors.New("that join key isn't whole: copy all of it, the part after the dot too")
	}
	return secret, print, nil
}

// MachineKey is a machine's own key for one gateway. Another gateway is given another, so neither can pass for the
// machine at the other.
func MachineKey(secret, print string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte("inferyard machine key for " + print))
	return "iy_machine_" + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// ErrStranger is what a machine says of a gateway that isn't the one its join key came from.
var ErrStranger = errors.New("what answers there isn't the gateway this machine's join key came from, so nothing was sent to it")

// Config is how an agent connects to the gateway with this fingerprint. Where the address was given as https, a proxy with
// a certificate of its own for that name is trusted too.
func Config(host, print string, named bool) *tls.Config {
	return &tls.Config{ServerName: host, NextProtos: []string{protocol, "http/1.1"}, MinVersion: tls.VersionTLS12,
		InsecureSkipVerify: true, // the check below takes its place
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 {
				return ErrStranger
			}
			leaf := s.PeerCertificates[0]
			if hmac.Equal([]byte(printOf(leaf)), []byte(print)) {
				return nil
			}
			if named {
				between := x509.NewCertPool()
				for _, c := range s.PeerCertificates[1:] {
					between.AddCert(c)
				}
				if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: between}); err == nil {
					return nil
				}
			}
			return ErrStranger
		}}
}
