package network

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/config"
)

const (
	// localTLSProxyHost is the fixed loopback endpoint inside 01_通用游戏客户端.apk's LocalHttpProxy.
	localTLSProxyHost = "127.0.0.1:40080"
	// tlsRecordHandshake is the first byte (0x16) of a TLS ClientHello record.
	tlsRecordHandshake      = 0x16
	dualPeekTimeout         = 10 * time.Second
	defaultHTTPMaxPeekConns = 256
)

func resolveHTTPMaxPeekConns() int {
	if raw := strings.TrimSpace(os.Getenv("AGF_HTTP_MAX_PEEK_CONNS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return defaultHTTPMaxPeekConns
}

// isLocalProxyTLSRequest reports whether r arrived over TLS from the client APK's
// LocalHttpProxy bridge, so HTTP/CDN URLs stay routed via 127.0.0.1:40080 while
// Battle/RTA TCP endpoints continue advertising the external tunnel address.
func isLocalProxyTLSRequest(r *http.Request) bool {
	return r != nil && r.TLS != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-AGF-Proxy")), "tls")
}

// newEphemeralSelfSignedTLSConfig generates an in-memory ECDSA P-256 certificate
// for dual HTTP+TLS listening on :40080 (used to bypass plaintext HTTP DPI blocks
// such as SakuraFrp domestic node 501 responses).
func newEphemeralSelfSignedTLSConfig() (*tls.Config, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now().Add(-1 * time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "AGFNEW-Gateway"},
		NotBefore:    now,
		NotAfter:     now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{
			net.ParseIP("127.0.0.1"),
			net.ParseIP("::1"),
			net.ParseIP("10.0.2.2"),
		},
		DNSNames: []string{"localhost"},
	}
	addSAN := func(raw string) {
		h := config.ExtractPublicHostname(raw)
		if h == "" {
			return
		}
		if ip := net.ParseIP(h); ip != nil {
			for _, existing := range tmpl.IPAddresses {
				if existing.Equal(ip) {
					return
				}
			}
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
			return
		}
		for _, existing := range tmpl.DNSNames {
			if existing == h {
				return
			}
		}
		tmpl.DNSNames = append(tmpl.DNSNames, h)
	}
	addSAN(os.Getenv("AGF_PUBLIC_HOST"))
	addSAN(os.Getenv("AGF_TCP_HOST"))

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, err
	}
	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
	}, nil
}

// peekByteConn replays a single already-peeked byte before reading from the underlying conn.
type peekByteConn struct {
	net.Conn
	hasPeeked bool
	peekByte  byte
}

func (c *peekByteConn) Read(p []byte) (int, error) {
	if c.hasPeeked {
		if len(p) == 0 {
			return 0, nil
		}
		p[0] = c.peekByte
		c.hasPeeked = false
		return 1, nil
	}
	return c.Conn.Read(p)
}

// dualHTTPListener accepts raw TCP connections and transparently serves both plain
// HTTP and TLS/HTTPS on the same listening port by inspecting the first byte (0x16 = TLS).
type dualHTTPListener struct {
	raw       net.Listener
	tlsCfg    *tls.Config
	connCh    chan net.Conn
	sem       chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func newDualHTTPListener(raw net.Listener, tlsCfg *tls.Config) *dualHTTPListener {
	maxPeek := resolveHTTPMaxPeekConns()
	dl := &dualHTTPListener{
		raw:    raw,
		tlsCfg: tlsCfg,
		connCh: make(chan net.Conn, 128),
		sem:    make(chan struct{}, maxPeek),
		done:   make(chan struct{}),
	}
	go dl.acceptLoop()
	return dl
}

func (dl *dualHTTPListener) acceptLoop() {
	for {
		c, err := dl.raw.Accept()
		if err != nil {
			dl.Close()
			return
		}
		select {
		case dl.sem <- struct{}{}:
			go dl.dispatchConn(c)
		default:
			log.Printf("[HTTP] WARN dual peek limit reached (%d); closing connection from %v", cap(dl.sem), c.RemoteAddr())
			_ = c.Close()
		}
	}
}

func (dl *dualHTTPListener) dispatchConn(c net.Conn) {
	defer func() { <-dl.sem }()
	_ = c.SetReadDeadline(time.Now().Add(dualPeekTimeout))
	var first [1]byte
	n, err := c.Read(first[:])
	_ = c.SetReadDeadline(time.Time{})
	if err != nil || n == 0 {
		_ = c.Close()
		return
	}
	pc := &peekByteConn{
		Conn:      c,
		hasPeeked: true,
		peekByte:  first[0],
	}
	var ready net.Conn = pc
	if first[0] == tlsRecordHandshake && dl.tlsCfg != nil {
		ready = tls.Server(pc, dl.tlsCfg)
	}
	select {
	case dl.connCh <- ready:
	case <-dl.done:
		_ = ready.Close()
	}
}

func (dl *dualHTTPListener) Accept() (net.Conn, error) {
	select {
	case c := <-dl.connCh:
		return c, nil
	case <-dl.done:
		return nil, net.ErrClosed
	}
}

func (dl *dualHTTPListener) Close() error {
	var err error
	dl.closeOnce.Do(func() {
		close(dl.done)
		err = dl.raw.Close()
	})
	return err
}

func (dl *dualHTTPListener) Addr() net.Addr {
	return dl.raw.Addr()
}
