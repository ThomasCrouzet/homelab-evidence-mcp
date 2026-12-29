package config

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// maxClientCertBytes bounds the PEM certificate chain file of one source.
	// It matches the ca_file bound, because a chain can hold several certificates.
	maxClientCertBytes = 1 << 20 // 1 MiB
	// maxClientKeyBytes bounds the PEM private key file of one source. A
	// private key is small, so a larger file is refused.
	maxClientKeyBytes = 64 << 10 // 64 KiB
)

// LoadClientCertificate reads the mTLS client certificate pair of one source.
// Both files must be regular files and not symbolic links. The private key
// file must be owner-only on Unix and user-only on Windows. The returned
// errors name the field and the problem, never the file content, because a
// parser error can echo key material.
func LoadClientCertificate(certPath, keyPath string) (tls.Certificate, error) {
	certPEM, err := readClientPEMFile(certPath, "client_cert_file", maxClientCertBytes, false)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM, err := readClientPEMFile(keyPath, "client_key_file", maxClientKeyBytes, true)
	if err != nil {
		return tls.Certificate{}, err
	}
	if !bytes.Contains(certPEM, []byte("-----BEGIN CERTIFICATE-----")) {
		return tls.Certificate{}, errors.New("client_cert_file: no PEM certificate found")
	}
	if !bytes.Contains(keyPEM, []byte("PRIVATE KEY-----")) {
		return tls.Certificate{}, errors.New("client_key_file: no PEM private key found")
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		// The parser error can name key material, so the message stays static.
		return tls.Certificate{}, errors.New("client_cert_file and client_key_file: the certificate and the private key do not match or the PEM data is invalid")
	}
	return pair, nil
}

// readClientPEMFile reads one bounded PEM file of a client certificate pair.
// The secret flag adds the owner-only checks that a private key needs.
func readClientPEMFile(path, field string, maxBytes int64, secret bool) ([]byte, error) {
	f, st, err := openRegularUnlinkedFile(path)
	if err != nil {
		if strings.Contains(err.Error(), "symlink") {
			return nil, fmt.Errorf("%s: file must not be a symlink", field)
		}
		if strings.Contains(err.Error(), "regular") {
			return nil, fmt.Errorf("%s: file is not a regular file", field)
		}
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	defer func() { _ = f.Close() }()
	if st.Size() > maxBytes {
		return nil, fmt.Errorf("%s: file exceeds %d bytes", field, maxBytes)
	}
	if secret {
		if insecureUnixPermissions(st.Mode()) {
			return nil, fmt.Errorf("%s: file is group or world accessible (use mode 0600 or tighter)", field)
		}
		if err := checkCredentialFileACL(path, "the file"); err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%s: file exceeds %d bytes", field, maxBytes)
	}
	return b, nil
}
