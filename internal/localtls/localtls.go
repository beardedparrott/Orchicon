// Package localtls provisions and manages Orchicon's per-user local Root CA,
// localhost leaf certificate, cross-platform trust store registration, and
// single-port TLS+HTTP/2 multiplexing so local browsers and desktop clients
// get real HTTP/2 (ALPN h2) without hitting HTTP/1.1's 6-connection-per-origin ceiling.
package localtls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// EnvTLSDir overrides the directory holding the local CA and leaf cert.
	EnvTLSDir = "ORCHICON_TLS_DIR"

	// CACommonName identifies the per-user Orchicon local development CA in
	// OS and browser trust stores.
	CACommonName = "Orchicon Local Development CA"

	caCertFile   = "rootCA.pem"
	caKeyFile    = "rootCA-key.pem"
	leafCertFile = "localhost.pem"
	leafKeyFile  = "localhost-key.pem"

	// caLifetime is 10 years for the per-user local Root CA.
	caLifetime = 10 * 365 * 24 * time.Hour
	// leafLifetime stays within Apple/Chromium's 825-day maximum for locally
	// issued leaf certificates.
	leafLifetime = 820 * 24 * time.Hour
	// leafRenewBefore triggers automatic leaf renewal when fewer than 30 days remain.
	leafRenewBefore = 30 * 24 * time.Hour
)

// Bundle describes the provisioned local CA and leaf certificate files on disk.
type Bundle struct {
	Dir         string
	CAPath      string
	CAKeyPath   string
	CertPath    string
	KeyPath     string
	CACert      *x509.Certificate
	LeafCert    *x509.Certificate
	CreatedCA   bool
	CreatedLeaf bool
}

// DefaultDir returns the per-user directory holding Orchicon's local TLS
// assets ($ORCHICON_TLS_DIR, else ~/.orchicon/tls).
func DefaultDir() string {
	if v := strings.TrimSpace(os.Getenv(EnvTLSDir)); v != "" {
		return v
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".orchicon", "tls")
	}
	return filepath.Join(os.TempDir(), "orchicon-tls")
}

// DefaultCAPath returns the default path of the per-user local Root CA PEM.
func DefaultCAPath() string { return filepath.Join(DefaultDir(), caCertFile) }

// DefaultCertPath returns the default path of the localhost leaf cert PEM.
func DefaultCertPath() string { return filepath.Join(DefaultDir(), leafCertFile) }

// DefaultKeyPath returns the default path of the localhost leaf private key PEM.
func DefaultKeyPath() string { return filepath.Join(DefaultDir(), leafKeyFile) }

// Ensure provisions (or reuses) a per-user Root CA and a localhost leaf
// certificate in dir covering localhost, 127.0.0.1, ::1, host.docker.internal,
// and any extraHosts (DNS names or IP literals).
func Ensure(dir string, extraHosts []string) (*Bundle, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("localtls: create dir %s: %w", dir, err)
	}

	b := &Bundle{
		Dir:       dir,
		CAPath:    filepath.Join(dir, caCertFile),
		CAKeyPath: filepath.Join(dir, caKeyFile),
		CertPath:  filepath.Join(dir, leafCertFile),
		KeyPath:   filepath.Join(dir, leafKeyFile),
	}

	caCert, caKey, err := loadCertAndKey(b.CAPath, b.CAKeyPath)
	if err != nil || !caValid(caCert) {
		caCert, caKey, err = generateCA()
		if err != nil {
			return nil, fmt.Errorf("localtls: generate root CA: %w", err)
		}
		if err := writeCertAndKey(b.CAPath, b.CAKeyPath, caCert.Raw, caKey); err != nil {
			return nil, fmt.Errorf("localtls: persist root CA: %w", err)
		}
		b.CreatedCA = true
	}
	b.CACert = caCert

	dnsNames, ipAddrs := desiredSANs(extraHosts)
	leafCert, _, err := loadCertAndKey(b.CertPath, b.KeyPath)
	if err != nil || b.CreatedCA || !leafValid(leafCert, caCert, dnsNames, ipAddrs) {
		var leafKey *ecdsa.PrivateKey
		var genErr error
		leafCert, leafKey, genErr = generateLeaf(caCert, caKey, dnsNames, ipAddrs)
		if genErr != nil {
			return nil, fmt.Errorf("localtls: generate leaf cert: %w", genErr)
		}
		if err := writeCertAndKey(b.CertPath, b.KeyPath, leafCert.Raw, leafKey); err != nil {
			return nil, fmt.Errorf("localtls: persist leaf cert: %w", err)
		}
		b.CreatedLeaf = true
	}
	b.LeafCert = leafCert

	return b, nil
}

// ServerTLSConfig loads a certificate/key pair and returns a *tls.Config
// configured for TLS 1.2+ with HTTP/2 (ALPN "h2") and HTTP/1.1 fallback.
func ServerTLSConfig(certFile, keyFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("localtls: load keypair (%s, %s): %w", certFile, keyFile, err)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"h2", "http/1.1"},
		Certificates: []tls.Certificate{cert},
	}, nil
}

// ClientTLSConfig returns a *tls.Config that trusts the OS system roots plus
// Orchicon's local Root CA (when present at caPath, or DefaultCAPath() if
// caPath is empty) and advertises HTTP/2 ("h2") via ALPN.
func ClientTLSConfig(caPath string, insecureSkipVerify bool) *tls.Config {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if strings.TrimSpace(caPath) == "" {
		caPath = DefaultCAPath()
	}
	if pemBytes, err := os.ReadFile(caPath); err == nil {
		pool.AppendCertsFromPEM(pemBytes)
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		RootCAs:            pool,
		NextProtos:         []string{"h2", "http/1.1"},
		InsecureSkipVerify: insecureSkipVerify,
	}
}

// HTTPTransport returns an HTTP/2-enabled *http.Transport that trusts the local
// Orchicon Root CA in addition to system roots.
func HTTPTransport(caPath string, insecureSkipVerify bool) *http.Transport {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.TLSClientConfig = ClientTLSConfig(caPath, insecureSkipVerify)
	base.ForceAttemptHTTP2 = true
	return base
}

// HTTPClient returns an *http.Client using HTTPTransport with the given timeout.
func HTTPClient(caPath string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: HTTPTransport(caPath, false),
	}
}

// CertFingerprintSHA256 returns the lowercase hex SHA-256 fingerprint of a PEM
// certificate file.
func CertFingerprintSHA256(certPath string) (string, error) {
	cert, err := LoadCertificate(certPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:]), nil
}

// LoadCertificate parses the first CERTIFICATE PEM block from path.
func LoadCertificate(certPath string) (*x509.Certificate, error) {
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("localtls: %s does not contain a CERTIFICATE PEM block", certPath)
	}
	return x509.ParseCertificate(block.Bytes)
}

func desiredSANs(extraHosts []string) ([]string, []net.IP) {
	dnsSet := map[string]struct{}{
		"localhost":            {},
		"host.docker.internal": {},
	}
	ipList := []net.IP{
		net.ParseIP("127.0.0.1"),
		net.ParseIP("::1"),
	}
	hasIP := func(ip net.IP) bool {
		for _, existing := range ipList {
			if existing.Equal(ip) {
				return true
			}
		}
		return false
	}
	for _, raw := range extraHosts {
		h := strings.TrimSpace(raw)
		if h == "" {
			continue
		}
		// Strip optional port if someone passed host:port (e.g. ExtraBind).
		if host, _, err := net.SplitHostPort(h); err == nil && host != "" {
			h = host
		}
		if ip := net.ParseIP(h); ip != nil {
			if !ip.IsUnspecified() && !hasIP(ip) {
				ipList = append(ipList, ip)
			}
			continue
		}
		dnsSet[strings.ToLower(h)] = struct{}{}
	}
	dnsNames := make([]string, 0, len(dnsSet))
	for name := range dnsSet {
		dnsNames = append(dnsNames, name)
	}
	slices.Sort(dnsNames)
	return dnsNames, ipList
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if n.Sign() == 0 {
		n.SetInt64(1)
	}
	return n, nil
}

func generateCA() (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   CACommonName,
			Organization: []string{"Orchicon"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(caLifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

func generateLeaf(caCert *x509.Certificate, caKey *ecdsa.PrivateKey, dnsNames []string, ipAddrs []net.IP) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	notAfter := now.Add(leafLifetime)
	if notAfter.After(caCert.NotAfter) {
		notAfter = caCert.NotAfter
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "localhost",
			Organization: []string{"Orchicon"},
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddrs,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

func caValid(cert *x509.Certificate) bool {
	if cert == nil || !cert.IsCA {
		return false
	}
	now := time.Now().UTC()
	return now.After(cert.NotBefore) && cert.NotAfter.Sub(now) > leafRenewBefore
}

func leafValid(leaf, ca *x509.Certificate, wantDNS []string, wantIPs []net.IP) bool {
	if leaf == nil || ca == nil {
		return false
	}
	now := time.Now().UTC()
	if now.Before(leaf.NotBefore) || leaf.NotAfter.Sub(now) < leafRenewBefore {
		return false
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:       pool,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return false
	}
	for _, name := range wantDNS {
		if !slices.Contains(leaf.DNSNames, name) {
			return false
		}
	}
	for _, wantIP := range wantIPs {
		found := false
		for _, haveIP := range leaf.IPAddresses {
			if haveIP.Equal(wantIP) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func loadCertAndKey(certPath, keyPath string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	cert, err := LoadCertificate(certPath)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, nil, err
	}
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return nil, nil, errors.New("no PEM block in key file")
	}
	var key *ecdsa.PrivateKey
	switch block.Type {
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	case "PRIVATE KEY":
		k, perr := x509.ParsePKCS8PrivateKey(block.Bytes)
		if perr != nil {
			return nil, nil, perr
		}
		ecKey, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, nil, errors.New("non-ECDSA key")
		}
		key = ecKey
	default:
		return nil, nil, fmt.Errorf("unexpected key PEM type %q", block.Type)
	}
	if err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

func writeCertAndKey(certPath, keyPath string, certDER []byte, key *ecdsa.PrivateKey) error {
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	if err := atomicWriteFile(keyPath, keyPEM, 0o600); err != nil {
		return err
	}
	return atomicWriteFile(certPath, certPEM, 0o644)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
