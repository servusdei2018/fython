//go:build unix

package vm

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/servusdei2018/fython/pkg/val"
)

type sslContextState struct {
	protocol       int
	checkHostname  bool
	verifyMode     int
	options        int64
	verifyFlags    int64
	hostFlags      int64
	minVersion     int // raw TLSVersion: -2 (minimum supported), -1 (maximum supported), 768..772
	maxVersion     int // raw TLSVersion; defaults 771 / -1
	alpnProtocols  []string
	certPool       *x509.CertPool
	certificates   []tls.Certificate
	ciphers        string
	cipherNames    []string // resolved TLS 1.0-1.2 OpenSSL names (default order, filtered)
	cipherIDs      []uint16 // Go-supported TLS 1.0-1.2 suite IDs for tls.Config
	ciphersSet     bool
	suites13       []uint16 // resolved TLS 1.3 suite IDs
	suites13Set    bool
	curveNames     []string // canonical lowercase group names
	curveIDs       []tls.CurveID
	groupsSet      bool
	keylogFilename string
}

type sslSocketState struct {
	tlsConn        *tls.Conn
	rawSock        val.Value
	fd             int
	serverSide     bool
	serverHostname string
	ctxState       *sslContextState
	handshakeDone  bool
	closed         bool
	mu             sync.Mutex
}

type sslBIOState struct {
	mu  sync.Mutex
	buf []byte
	eof bool
}

var (
	sslContextMap sync.Map // map[*val.PyInstance]*sslContextState
	sslSocketMap  sync.Map // map[*val.PyInstance]*sslSocketState
	sslBIOMap     sync.Map // map[*val.PyInstance]*sslBIOState
)

// Raw TLSVersion values from the ssl module (PROTO_* constants).
const (
	sslProtoMinSupported = -2
	sslProtoMaxSupported = -1
	sslProtoSSLv3        = 768
	sslProtoTLSv1        = 769
	sslProtoTLSv1_1      = 770
	sslProtoTLSv1_2      = 771
	sslProtoTLSv1_3      = 772
)

//go:noinline
func sslCheckVersion(raw int) bool {
	switch raw {
	case sslProtoMinSupported, sslProtoMaxSupported,
		sslProtoSSLv3, sslProtoTLSv1, sslProtoTLSv1_1,
		sslProtoTLSv1_2, sslProtoTLSv1_3:
		return true
	}
	return false
}

//go:noinline
func sslTLSVersion(raw int) uint16 {
	switch raw {
	case sslProtoTLSv1:
		return tls.VersionTLS10
	case sslProtoTLSv1_1:
		return tls.VersionTLS11
	case sslProtoTLSv1_2:
		return tls.VersionTLS12
	case sslProtoTLSv1_3:
		return tls.VersionTLS13
	case sslProtoSSLv3:
		return tls.VersionTLS10 // SSLv3 unsupported; closest floor
	default: // -2 / -1: let crypto/tls choose
		return 0
	}
}

type sslCipherInfo struct {
	opensslName  string
	opensslID    uint16
	goID         uint16 // 0 when unsupported by crypto/tls
	tls13        bool
	inDefault    bool
	protocol     string
	kx, au       string
	enc, mac     string
	strengthBits int
	algBits      int
	aead         bool
	symmetric    string
	digest       string // "" renders as None
	kea, auth    string
}

//go:noinline
func sslCipherDescription(c *sslCipherInfo) string {
	return fmt.Sprintf("%-31s%s Kx=%-9sAu=%-6sEnc=%-23sMac=%s",
		c.opensslName, c.protocol, c.kx, c.au, c.enc, c.mac)
}

// Cipher table in CPython get_ciphers() default order, plus a few extra
// selectable names (AES128-SHA verified against CPython 3.15.2).
var sslCipherTable = []sslCipherInfo{
	{opensslName: "TLS_AES_256_GCM_SHA384", opensslID: 0x1302, goID: 0x1302, tls13: true, inDefault: true, protocol: "TLSv1.3", kx: "any", au: "any", enc: "AESGCM(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "aes-256-gcm", kea: "kx-any", auth: "auth-any"},
	{opensslName: "TLS_CHACHA20_POLY1305_SHA256", opensslID: 0x1303, goID: 0x1303, tls13: true, inDefault: true, protocol: "TLSv1.3", kx: "any", au: "any", enc: "CHACHA20/POLY1305(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "chacha20-poly1305", kea: "kx-any", auth: "auth-any"},
	{opensslName: "TLS_AES_128_GCM_SHA256", opensslID: 0x1301, goID: 0x1301, tls13: true, inDefault: true, protocol: "TLSv1.3", kx: "any", au: "any", enc: "AESGCM(128)", mac: "AEAD", strengthBits: 128, algBits: 128, aead: true, symmetric: "aes-128-gcm", kea: "kx-any", auth: "auth-any"},
	{opensslName: "ECDHE-ECDSA-AES256-GCM-SHA384", opensslID: 0xC02C, goID: 0xC02C, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "ECDSA", enc: "AESGCM(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "aes-256-gcm", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-RSA-AES256-GCM-SHA384", opensslID: 0xC030, goID: 0xC030, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "RSA", enc: "AESGCM(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "aes-256-gcm", kea: "kx-ecdhe", auth: "auth-rsa"},
	{opensslName: "ECDHE-ECDSA-AES128-GCM-SHA256", opensslID: 0xC02B, goID: 0xC02B, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "ECDSA", enc: "AESGCM(128)", mac: "AEAD", strengthBits: 128, algBits: 128, aead: true, symmetric: "aes-128-gcm", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-RSA-AES128-GCM-SHA256", opensslID: 0xC02F, goID: 0xC02F, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "RSA", enc: "AESGCM(128)", mac: "AEAD", strengthBits: 128, algBits: 128, aead: true, symmetric: "aes-128-gcm", kea: "kx-ecdhe", auth: "auth-rsa"},
	{opensslName: "ECDHE-ECDSA-CHACHA20-POLY1305", opensslID: 0xCCA9, goID: 0xCCA9, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "ECDSA", enc: "CHACHA20/POLY1305(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "chacha20-poly1305", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-RSA-CHACHA20-POLY1305", opensslID: 0xCCA8, goID: 0xCCA8, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "RSA", enc: "CHACHA20/POLY1305(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "chacha20-poly1305", kea: "kx-ecdhe", auth: "auth-rsa"},
	{opensslName: "ECDHE-ECDSA-AES256-SHA384", opensslID: 0xC024, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "ECDSA", enc: "AES(256)", mac: "SHA384", strengthBits: 256, algBits: 256, symmetric: "aes-256-cbc", digest: "sha384", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-RSA-AES256-SHA384", opensslID: 0xC028, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "RSA", enc: "AES(256)", mac: "SHA384", strengthBits: 256, algBits: 256, symmetric: "aes-256-cbc", digest: "sha384", kea: "kx-ecdhe", auth: "auth-rsa"},
	{opensslName: "ECDHE-ECDSA-AES128-SHA256", opensslID: 0xC023, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "ECDSA", enc: "AES(128)", mac: "SHA256", strengthBits: 128, algBits: 128, symmetric: "aes-128-cbc", digest: "sha256", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-RSA-AES128-SHA256", opensslID: 0xC027, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "ECDH", au: "RSA", enc: "AES(128)", mac: "SHA256", strengthBits: 128, algBits: 128, symmetric: "aes-128-cbc", digest: "sha256", kea: "kx-ecdhe", auth: "auth-rsa"},
	{opensslName: "DHE-RSA-AES256-GCM-SHA384", opensslID: 0x009F, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "DH", au: "RSA", enc: "AESGCM(256)", mac: "AEAD", strengthBits: 256, algBits: 256, aead: true, symmetric: "aes-256-gcm", kea: "kx-dhe", auth: "auth-rsa"},
	{opensslName: "DHE-RSA-AES128-GCM-SHA256", opensslID: 0x009E, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "DH", au: "RSA", enc: "AESGCM(128)", mac: "AEAD", strengthBits: 128, algBits: 128, aead: true, symmetric: "aes-128-gcm", kea: "kx-dhe", auth: "auth-rsa"},
	{opensslName: "DHE-RSA-AES256-SHA256", opensslID: 0x006B, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "DH", au: "RSA", enc: "AES(256)", mac: "SHA256", strengthBits: 256, algBits: 256, symmetric: "aes-256-cbc", digest: "sha256", kea: "kx-dhe", auth: "auth-rsa"},
	{opensslName: "DHE-RSA-AES128-SHA256", opensslID: 0x0067, goID: 0, inDefault: true, protocol: "TLSv1.2", kx: "DH", au: "RSA", enc: "AES(128)", mac: "SHA256", strengthBits: 128, algBits: 128, symmetric: "aes-128-cbc", digest: "sha256", kea: "kx-dhe", auth: "auth-rsa"},
	{opensslName: "AES128-SHA", opensslID: 0x002F, goID: 0, protocol: "SSLv3", kx: "RSA", au: "RSA", enc: "AES(128)", mac: "SHA1", strengthBits: 128, algBits: 128, symmetric: "aes-128-cbc", digest: "sha1", kea: "kx-rsa", auth: "auth-rsa"},
	{opensslName: "AES256-SHA", opensslID: 0x0035, goID: 0, protocol: "SSLv3", kx: "RSA", au: "RSA", enc: "AES(256)", mac: "SHA1", strengthBits: 256, algBits: 256, symmetric: "aes-256-cbc", digest: "sha1", kea: "kx-rsa", auth: "auth-rsa"},
	{opensslName: "ECDHE-ECDSA-AES128-SHA", opensslID: 0xC009, goID: 0xC009, protocol: "TLSv1", kx: "ECDH", au: "ECDSA", enc: "AES(128)", mac: "SHA1", strengthBits: 128, algBits: 128, symmetric: "aes-128-cbc", digest: "sha1", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-ECDSA-AES256-SHA", opensslID: 0xC00A, goID: 0xC00A, protocol: "TLSv1", kx: "ECDH", au: "ECDSA", enc: "AES(256)", mac: "SHA1", strengthBits: 256, algBits: 256, symmetric: "aes-256-cbc", digest: "sha1", kea: "kx-ecdhe", auth: "auth-ecdsa"},
	{opensslName: "ECDHE-RSA-AES128-SHA", opensslID: 0xC013, goID: 0xC013, protocol: "TLSv1", kx: "ECDH", au: "RSA", enc: "AES(128)", mac: "SHA1", strengthBits: 128, algBits: 128, symmetric: "aes-128-cbc", digest: "sha1", kea: "kx-ecdhe", auth: "auth-rsa"},
	{opensslName: "ECDHE-RSA-AES256-SHA", opensslID: 0xC014, goID: 0xC014, protocol: "TLSv1", kx: "ECDH", au: "RSA", enc: "AES(256)", mac: "SHA1", strengthBits: 256, algBits: 256, symmetric: "aes-256-cbc", digest: "sha1", kea: "kx-ecdhe", auth: "auth-rsa"},
}

//go:noinline
func sslFindCipher(name string) *sslCipherInfo {
	for i := range sslCipherTable {
		if sslCipherTable[i].opensslName == name {
			return &sslCipherTable[i]
		}
	}
	return nil
}

//go:noinline
func sslCipherKeywordMatch(c *sslCipherInfo, kw string) bool {
	switch kw {
	case "DEFAULT":
		return c.inDefault
	case "ALL":
		return true
	case "HIGH":
		return c.strengthBits >= 128
	case "MEDIUM":
		return c.strengthBits == 128 && !c.aead
	case "LOW":
		return c.strengthBits < 128
	case "TLSV1.3":
		return c.tls13
	case "TLSV1.2", "TLSV1.1", "TLSV1", "SSLV3", "TLSV1.0":
		return !c.tls13
	case "ECDHE", "ECCDH", "ECDH":
		return strings.HasPrefix(c.kea, "kx-ecdhe")
	case "ECDSA":
		return c.auth == "auth-ecdsa"
	case "RSA", "KRSA", "ARSA":
		return c.auth == "auth-rsa"
	case "EDH", "DHE", "DH", "KEDH":
		return c.kea == "kx-dhe"
	case "AESGCM", "AES":
		return strings.Contains(c.symmetric, "aes")
	case "CHACHA20":
		return strings.Contains(c.symmetric, "chacha20")
	case "SHA", "SHA1":
		return c.digest == "sha1" || c.digest == "sha384" || c.digest == "sha256" || c.mac == "AEAD"
	case "SHA256":
		return c.digest == "sha256"
	case "SHA384":
		return c.digest == "sha384"
	case "GCM":
		return strings.Contains(c.enc, "GCM")
	case "CBC":
		return strings.Contains(c.symmetric, "cbc")
	case "AEAD":
		return c.aead
	case "ENULL", "ANULL", "NULL", "PSK", "SRP":
		return false
	}
	return false
}

// Group table: canonical lowercase name -> CurveID (Go-supported only).
var sslGroupTable = []struct {
	name string
	id   tls.CurveID
}{
	{"x25519", tls.X25519},
	{"secp256r1", tls.CurveP256},
	{"secp384r1", tls.CurveP384},
	{"secp521r1", tls.CurveP521},
}

var sslDefaultGroups = []string{"x25519", "secp256r1", "secp384r1", "secp521r1"}

//go:noinline
func sslFindGroup(name string) (tls.CurveID, string, bool) {
	lower := strings.ToLower(name)
	if lower == "prime256v1" {
		lower = "secp256r1"
	}
	for _, g := range sslGroupTable {
		if g.name == lower {
			return g.id, g.name, true
		}
	}
	return 0, "", false
}

// sslRaiseSSLError builds an SSLError-family exception with errno/strerror/
// library/reason attributes populated (never None), then raises it.
//
//go:noinline
func sslRaiseSSLError(ctx *val.ExecContext, typ *val.PyType, reason, msg string) val.Value {
	exc := val.NewException(typ, msg)
	inst := exc.AsInstance()
	inst.SetAttr(val.InternString("errno"), val.Int64Val(1))
	inst.SetAttr(val.InternString("strerror"), val.NewStringVal(msg))
	inst.SetAttr(val.InternString("library"), val.NewStringVal("SSL"))
	inst.SetAttr(val.InternString("reason"), val.NewStringVal(reason))
	ctx.Raise(exc)
	return val.NoneVal()
}

// sslClassifyHandshakeError maps a Go TLS handshake failure onto an
// SSLError-family type plus a short reason tag.
//
//go:noinline
func sslClassifyHandshakeError(err error, certType, sslType *val.PyType) (*val.PyType, string) {
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return certType, "CERTIFICATE_VERIFY_FAILED"
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return certType, "CERTIFICATE_VERIFY_FAILED"
	}
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return certType, "CERTIFICATE_VERIFY_FAILED"
	}
	if _, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		return certType, "CERTIFICATE_VERIFY_FAILED"
	}
	msg := err.Error()
	if strings.Contains(msg, "no supported versions satisfy MinVersion and MaxVersion") ||
		strings.Contains(msg, "no protocols available") {
		return sslType, "NO_PROTOCOLS_AVAILABLE"
	}
	if strings.Contains(msg, "no cipher suite supported") {
		return sslType, "NO_CIPHERS_AVAILABLE"
	}
	return sslType, "TLS_ERROR"
}

// sslVerifyChainFunc returns a VerifyConnection callback that verifies the
// peer chain against pool without checking any DNS name. Used when hostname
// checking is disabled; chain verification is never bypassed.
//
//go:noinline
func sslVerifyChainFunc(pool *x509.CertPool) func(tls.ConnectionState) error {
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return nil
		}
		opts := x509.VerifyOptions{
			Roots:         pool,
			CurrentTime:   time.Now(),
			Intermediates: x509.NewCertPool(),
		}
		for _, c := range cs.PeerCertificates[1:] {
			opts.Intermediates.AddCert(c)
		}
		_, err := cs.PeerCertificates[0].Verify(opts)
		return err
	}
}

func (e *Engine) createSSLModule() val.Value {
	modVal := val.NewModuleVal("_ssl", "TLS/SSL wrapper module using crypto/tls")
	mod := modVal.AsModule()

	// Versions
	mod.Dict.Set(val.InternString("OPENSSL_VERSION_NUMBER"), val.Int64Val(0x30000000))
	mod.Dict.Set(val.InternString("OPENSSL_VERSION_INFO"), val.NewTupleVal(
		val.Int64Val(3), val.Int64Val(0), val.Int64Val(0), val.Int64Val(0), val.Int64Val(0),
	))
	mod.Dict.Set(val.InternString("OPENSSL_VERSION"), val.NewStringVal("OpenSSL 3.0.0 (Go crypto/tls)"))
	mod.Dict.Set(val.InternString("_OPENSSL_API_VERSION"), val.NewTupleVal(
		val.Int64Val(3), val.Int64Val(0), val.Int64Val(0), val.Int64Val(0), val.Int64Val(0),
	))
	mod.Dict.Set(val.InternString("_DEFAULT_CIPHERS"), val.NewStringVal("DEFAULT:!aNULL:!eNULL:!MD5:!3DES:!DES:!RC4:!IDEA:!SEED:!aDSS:!SRP:!PSK"))

	// Features
	mod.Dict.Set(val.InternString("HAS_SNI"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_ECDH"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_NPN"), val.BoolVal(false))
	mod.Dict.Set(val.InternString("HAS_ALPN"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_SSLv2"), val.BoolVal(false))
	mod.Dict.Set(val.InternString("HAS_SSLv3"), val.BoolVal(false))
	mod.Dict.Set(val.InternString("HAS_TLSv1"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_TLSv1_1"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_TLSv1_2"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_TLSv1_3"), val.BoolVal(true))
	mod.Dict.Set(val.InternString("HAS_PSK"), val.BoolVal(false))
	mod.Dict.Set(val.InternString("HAS_PSK_TLS13"), val.BoolVal(false))
	mod.Dict.Set(val.InternString("HAS_PHA"), val.BoolVal(false))

	// Protocols
	mod.Dict.Set(val.InternString("PROTOCOL_SSLv23"), val.Int64Val(2))
	mod.Dict.Set(val.InternString("PROTOCOL_TLS"), val.Int64Val(2))
	mod.Dict.Set(val.InternString("PROTOCOL_TLSv1"), val.Int64Val(3))
	mod.Dict.Set(val.InternString("PROTOCOL_TLSv1_1"), val.Int64Val(4))
	mod.Dict.Set(val.InternString("PROTOCOL_TLSv1_2"), val.Int64Val(5))
	mod.Dict.Set(val.InternString("PROTOCOL_TLS_CLIENT"), val.Int64Val(16))
	mod.Dict.Set(val.InternString("PROTOCOL_TLS_SERVER"), val.Int64Val(17))

	// Options
	mod.Dict.Set(val.InternString("OP_ALL"), val.Int64Val(0x80000040))
	mod.Dict.Set(val.InternString("OP_ENABLE_KTLS"), val.Int64Val(0x8))
	mod.Dict.Set(val.InternString("OP_IGNORE_UNEXPECTED_EOF"), val.Int64Val(0x80))
	mod.Dict.Set(val.InternString("OP_LEGACY_SERVER_CONNECT"), val.Int64Val(0x4))
	mod.Dict.Set(val.InternString("OP_NO_SSLv2"), val.Int64Val(0x01000000))
	mod.Dict.Set(val.InternString("OP_NO_SSLv3"), val.Int64Val(0x02000000))
	mod.Dict.Set(val.InternString("OP_NO_TLSv1"), val.Int64Val(0x04000000))
	mod.Dict.Set(val.InternString("OP_NO_TLSv1_1"), val.Int64Val(0x10000000))
	mod.Dict.Set(val.InternString("OP_NO_TLSv1_2"), val.Int64Val(0x08000000))
	mod.Dict.Set(val.InternString("OP_NO_TLSv1_3"), val.Int64Val(0x20000000))
	mod.Dict.Set(val.InternString("OP_CIPHER_SERVER_PREFERENCE"), val.Int64Val(0x00400000))
	mod.Dict.Set(val.InternString("OP_SINGLE_DH_USE"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("OP_SINGLE_ECDH_USE"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("OP_NO_TICKET"), val.Int64Val(0x00004000))
	mod.Dict.Set(val.InternString("OP_NO_COMPRESSION"), val.Int64Val(0x00020000))
	mod.Dict.Set(val.InternString("OP_NO_RENEGOTIATION"), val.Int64Val(0x40000000))
	mod.Dict.Set(val.InternString("OP_ENABLE_MIDDLEBOX_COMPAT"), val.Int64Val(0x00100000))

	// Alert Descriptions
	mod.Dict.Set(val.InternString("ALERT_DESCRIPTION_CLOSE_NOTIFY"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("ALERT_DESCRIPTION_UNEXPECTED_MESSAGE"), val.Int64Val(10))
	mod.Dict.Set(val.InternString("ALERT_DESCRIPTION_BAD_RECORD_MAC"), val.Int64Val(20))
	mod.Dict.Set(val.InternString("ALERT_DESCRIPTION_HANDSHAKE_FAILURE"), val.Int64Val(40))
	mod.Dict.Set(val.InternString("ALERT_DESCRIPTION_CERTIFICATE_UNKNOWN"), val.Int64Val(46))
	mod.Dict.Set(val.InternString("ALERT_DESCRIPTION_INTERNAL_ERROR"), val.Int64Val(80))

	// SSL Errors
	mod.Dict.Set(val.InternString("SSL_ERROR_ZERO_RETURN"), val.Int64Val(6))
	mod.Dict.Set(val.InternString("SSL_ERROR_WANT_READ"), val.Int64Val(2))
	mod.Dict.Set(val.InternString("SSL_ERROR_WANT_WRITE"), val.Int64Val(3))
	mod.Dict.Set(val.InternString("SSL_ERROR_WANT_X509_LOOKUP"), val.Int64Val(4))
	mod.Dict.Set(val.InternString("SSL_ERROR_SYSCALL"), val.Int64Val(5))
	mod.Dict.Set(val.InternString("SSL_ERROR_SSL"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("SSL_ERROR_WANT_CONNECT"), val.Int64Val(7))
	mod.Dict.Set(val.InternString("SSL_ERROR_EOF"), val.Int64Val(8))
	mod.Dict.Set(val.InternString("SSL_ERROR_INVALID_ERROR_CODE"), val.Int64Val(10))

	// Verify Flags & Modes
	mod.Dict.Set(val.InternString("VERIFY_DEFAULT"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("VERIFY_CRL_CHECK_LEAF"), val.Int64Val(0x4))
	mod.Dict.Set(val.InternString("VERIFY_CRL_CHECK_CHAIN"), val.Int64Val(0xc))
	mod.Dict.Set(val.InternString("VERIFY_X509_STRICT"), val.Int64Val(0x20))
	mod.Dict.Set(val.InternString("HOSTFLAG_NEVER_CHECK_SUBJECT"), val.Int64Val(0x20))
	mod.Dict.Set(val.InternString("VERIFY_X509_PARTIAL_CHAIN"), val.Int64Val(0x80000))

	mod.Dict.Set(val.InternString("CERT_NONE"), val.Int64Val(0))
	mod.Dict.Set(val.InternString("CERT_OPTIONAL"), val.Int64Val(1))
	mod.Dict.Set(val.InternString("CERT_REQUIRED"), val.Int64Val(2))

	// Proto constants
	mod.Dict.Set(val.InternString("PROTO_MINIMUM_SUPPORTED"), val.Int64Val(-2))
	mod.Dict.Set(val.InternString("PROTO_SSLv3"), val.Int64Val(0x0300))
	mod.Dict.Set(val.InternString("PROTO_TLSv1"), val.Int64Val(0x0301))
	mod.Dict.Set(val.InternString("PROTO_TLSv1_1"), val.Int64Val(0x0302))
	mod.Dict.Set(val.InternString("PROTO_TLSv1_2"), val.Int64Val(0x0303))
	mod.Dict.Set(val.InternString("PROTO_TLSv1_3"), val.Int64Val(0x0304))
	mod.Dict.Set(val.InternString("PROTO_MAXIMUM_SUPPORTED"), val.Int64Val(-1))

	// Exceptions: distinct SSLError subclasses (never aliases).
	sslErrorType := val.MustNewType("SSLError", []*val.PyType{val.OSErrorType}, nil)
	sslCertVerificationErrorType := val.MustNewType("SSLCertVerificationError", []*val.PyType{sslErrorType}, nil)
	sslWantReadErrorType := val.MustNewType("SSLWantReadError", []*val.PyType{sslErrorType}, nil)
	sslWantWriteErrorType := val.MustNewType("SSLWantWriteError", []*val.PyType{sslErrorType}, nil)
	sslZeroReturnErrorType := val.MustNewType("SSLZeroReturnError", []*val.PyType{sslErrorType}, nil)
	sslSyscallErrorType := val.MustNewType("SSLSyscallError", []*val.PyType{sslErrorType}, nil)
	sslEOFErrorType := val.MustNewType("SSLEOFError", []*val.PyType{sslErrorType}, nil)
	mod.Dict.Set(val.InternString("SSLError"), val.TypeVal(sslErrorType))
	mod.Dict.Set(val.InternString("SSLZeroReturnError"), val.TypeVal(sslZeroReturnErrorType))
	mod.Dict.Set(val.InternString("SSLWantReadError"), val.TypeVal(sslWantReadErrorType))
	mod.Dict.Set(val.InternString("SSLWantWriteError"), val.TypeVal(sslWantWriteErrorType))
	mod.Dict.Set(val.InternString("SSLSyscallError"), val.TypeVal(sslSyscallErrorType))
	mod.Dict.Set(val.InternString("SSLEOFError"), val.TypeVal(sslEOFErrorType))
	mod.Dict.Set(val.InternString("SSLCertVerificationError"), val.TypeVal(sslCertVerificationErrorType))

	// doTLSHandshake runs the handshake and raises a classified SSLError.
	doTLSHandshake := func(ctx *val.ExecContext, conn *tls.Conn) bool {
		if err := conn.Handshake(); err != nil {
			typ, reason := sslClassifyHandshakeError(err, sslCertVerificationErrorType, sslErrorType)
			sslRaiseSSLError(ctx, typ, reason, err.Error())
			return false
		}
		return true
	}

	// Functions: txt2obj, nid2obj, RAND_status, RAND_add, RAND_bytes, get_sigalgs
	mod.Dict.Set(val.InternString("txt2obj"), val.NewModuleFuncVal("txt2obj", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewTupleVal(val.Int64Val(0), val.NewStringVal(""), val.NewStringVal(""), val.NewStringVal(""))
	}))
	mod.Dict.Set(val.InternString("nid2obj"), val.NewModuleFuncVal("nid2obj", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewTupleVal(val.Int64Val(0), val.NewStringVal(""), val.NewStringVal(""), val.NewStringVal(""))
	}))
	mod.Dict.Set(val.InternString("RAND_status"), val.NewModuleFuncVal("RAND_status", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(1)
	}))
	mod.Dict.Set(val.InternString("RAND_add"), val.NewModuleFuncVal("RAND_add", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))
	mod.Dict.Set(val.InternString("RAND_bytes"), val.NewModuleFuncVal("RAND_bytes", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "RAND_bytes() missing required argument 'num'"))
			return val.NoneVal()
		}
		if args[0].IsBigInt() {
			ctx.Raise(val.NewException(val.OverflowErrorType, "Python int too large to convert to C int"))
			return val.NoneVal()
		}
		if !args[0].IsInt64() && !args[0].IsBool() {
			ctx.Raise(val.NewException(val.TypeErrorType, "'num' must be int"))
			return val.NoneVal()
		}
		n64 := args[0].AsInt64()
		if n64 < 0 {
			ctx.Raise(val.NewException(val.ValueErrorType, "num must be positive"))
			return val.NoneVal()
		}
		if n64 == 0 {
			return val.NewBytesVal([]byte{})
		}
		if n64 > 2147483647 {
			ctx.Raise(val.NewException(val.OverflowErrorType, "Python int too large to convert to C int"))
			return val.NoneVal()
		}
		n := int(n64)
		var b []byte
		func() {
			defer func() {
				_ = recover()
			}()
			b = make([]byte, n)
		}()
		if len(b) != n {
			ctx.Raise(val.NewException(val.MemoryErrorType, "out of memory"))
			return val.NoneVal()
		}
		_, _ = rand.Read(b)
		return val.NewBytesVal(b)
	}))
	mod.Dict.Set(val.InternString("get_sigalgs"), val.NewModuleFuncVal("get_sigalgs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewListVal()
	}))

	mod.Dict.Set(val.InternString("get_default_verify_paths"), val.NewModuleFuncVal("get_default_verify_paths", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewTupleVal(
			val.NewStringVal("SSL_CERT_FILE"),
			val.NewStringVal("/etc/pki/tls/cert.pem"),
			val.NewStringVal("SSL_CERT_DIR"),
			val.NewStringVal("/etc/pki/tls/certs"),
		)
	}))

	// SSLSession dummy class
	sslSessionType := val.MustNewType("SSLSession", []*val.PyType{val.ObjectType}, nil)
	mod.Dict.Set(val.InternString("SSLSession"), val.TypeVal(sslSessionType))

	// MemoryBIO: single-goroutine in-memory buffer. Full buffer semantics:
	// write appends, read drains, pending reports buffered bytes, eof is true
	// once write_eof was called and the buffer drained.
	memoryBIOType := val.MustNewType("MemoryBIO", []*val.PyType{val.ObjectType}, nil)
	memoryBIOType.Dict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("MemoryBIO.__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "MemoryBIO.__init__() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		if self.IsInstance() {
			sslBIOMap.Store(self.AsInstance(), &sslBIOState{})
		}
		return val.NoneVal()
	}))
	getBIOState := func(ctx *val.ExecContext, self val.Value) (*sslBIOState, bool) {
		if !self.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a 'MemoryBIO' object"))
			return nil, false
		}
		if v, ok := sslBIOMap.Load(self.AsInstance()); ok {
			return v.(*sslBIOState), true
		}
		bio := &sslBIOState{}
		sslBIOMap.Store(self.AsInstance(), bio)
		return bio, true
	}
	memoryBIOType.Dict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		bio, ok := getBIOState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "write() takes 1 argument"))
			return val.NoneVal()
		}
		var data []byte
		switch {
		case args[1].IsBytes():
			data = args[1].AsBytes().Data
		case args[1].IsByteArray():
			data = args[1].AsByteArray().Data
		case args[1].IsMemoryView():
			data = args[1].AsMemoryView().Buf
		default:
			ctx.Raise(val.NewException(val.TypeErrorType, "a bytes-like object is required"))
			return val.NoneVal()
		}
		bio.mu.Lock()
		defer bio.mu.Unlock()
		bio.buf = append(bio.buf, data...)
		return val.Int64Val(int64(len(data)))
	}))
	memoryBIOType.Dict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		bio, ok := getBIOState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		n := -1
		if len(args) > 1 && !args[1].IsNone() {
			n64, ok := socketInt64(ctx, args[1], "length")
			if !ok {
				return val.NoneVal()
			}
			n = int(n64)
		}
		bio.mu.Lock()
		defer bio.mu.Unlock()
		if n < 0 || n > len(bio.buf) {
			n = len(bio.buf)
		}
		out := make([]byte, n)
		copy(out, bio.buf[:n])
		bio.buf = append([]byte(nil), bio.buf[n:]...)
		return val.NewBytesVal(out)
	}))
	pendingGet := val.NewBuiltinFuncVal("pending", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		bio, ok := getBIOState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		bio.mu.Lock()
		defer bio.mu.Unlock()
		return val.Int64Val(int64(len(bio.buf)))
	})
	eofGet := val.NewBuiltinFuncVal("eof", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		bio, ok := getBIOState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		bio.mu.Lock()
		defer bio.mu.Unlock()
		return val.BoolVal(bio.eof && len(bio.buf) == 0)
	})
	memoryBIOType.Dict.Set(val.InternString("pending"), val.NewPropertyVal(pendingGet, val.NoneVal(), val.NoneVal()))
	memoryBIOType.Dict.Set(val.InternString("eof"), val.NewPropertyVal(eofGet, val.NoneVal(), val.NoneVal()))
	memoryBIOType.Dict.Set(val.InternString("write_eof"), val.NewBuiltinFuncVal("write_eof", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		bio, ok := getBIOState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		bio.mu.Lock()
		defer bio.mu.Unlock()
		bio.eof = true
		return val.NoneVal()
	}))
	memoryBIOType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(memoryBIOType)
		initArgs := append([]val.Value{inst}, args...)
		if initFn, ok := memoryBIOType.Dict.Get(val.InternString("__init__")); ok && initFn.IsBuiltinFunc() {
			initFn.AsBuiltinFunc().Fn(ctx, initFn, initArgs, kwnames)
			if ctx.HasException() {
				return val.NoneVal()
			}
		}
		return inst
	}
	mod.Dict.Set(val.InternString("MemoryBIO"), val.TypeVal(memoryBIOType))

	// _SSLSocket type
	sslSocketTypeDict := val.NewDictVal(32).AsDict()
	sslSocketType := val.MustNewType("_SSLSocket", []*val.PyType{val.ObjectType}, sslSocketTypeDict)

	// _SSLContext type
	sslContextTypeDict := val.NewDictVal(32).AsDict()
	sslContextType := val.MustNewType("_SSLContext", []*val.PyType{val.ObjectType}, sslContextTypeDict)
	mod.Dict.Set(val.InternString("_SSLContext"), val.TypeVal(sslContextType))
	sslContextType.Slots.TpCall = func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		inst := val.NewInstanceOfType(sslContextType)
		initArgs := append([]val.Value{inst}, args...)
		if initFn, ok := sslContextTypeDict.Get(val.InternString("__init__")); ok && initFn.IsBuiltinFunc() {
			initFn.AsBuiltinFunc().Fn(ctx, initFn, initArgs, kwnames)
			if ctx.HasException() {
				return val.NoneVal()
			}
		}
		return inst
	}

	// Helper to extract *sslContextState
	getContextState := func(ctx *val.ExecContext, inst val.Value) (*sslContextState, bool) {
		if !inst.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a '_SSLContext' object"))
			return nil, false
		}
		if v, ok := sslContextMap.Load(inst.AsInstance()); ok {
			return v.(*sslContextState), true
		}
		ctx.Raise(val.NewException(val.ValueErrorType, "uninitialized _SSLContext"))
		return nil, false
	}

	// Helper to extract *sslSocketState
	getSSLSocketState := func(ctx *val.ExecContext, inst val.Value) (*sslSocketState, bool) {
		if !inst.IsInstance() {
			ctx.Raise(val.NewException(val.TypeErrorType, "descriptor requires a '_SSLSocket' object"))
			return nil, false
		}
		if v, ok := sslSocketMap.Load(inst.AsInstance()); ok {
			return v.(*sslSocketState), true
		}
		ctx.Raise(val.NewException(val.ValueErrorType, "uninitialized _SSLSocket"))
		return nil, false
	}

	// _SSLContext.__init__(protocol)
	sslContextTypeDict.Set(val.InternString("__init__"), val.NewBuiltinFuncVal("_SSLContext.__init__", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 1 {
			ctx.Raise(val.NewException(val.TypeErrorType, "_SSLContext.__init__() takes at least 1 argument"))
			return val.NoneVal()
		}
		self := args[0]
		proto := 2 // PROTOCOL_TLS
		if len(args) > 1 && !args[1].IsNone() {
			p64, ok := socketInt64(ctx, args[1], "protocol")
			if !ok {
				return val.NoneVal()
			}
			proto = int(p64)
		}
		st := &sslContextState{
			protocol:      proto,
			checkHostname: false,
			verifyMode:    0, // CERT_NONE
			hostFlags:     4, // X509_CHECK_FLAG_NO_PARTIAL_WILDCARDS
			minVersion:    sslProtoTLSv1_2,
			maxVersion:    sslProtoMaxSupported,
		}
		if proto == 16 { // PROTOCOL_TLS_CLIENT
			st.verifyMode = 2 // CERT_REQUIRED
			st.checkHostname = true
		}
		sslContextMap.Store(self.AsInstance(), st)
		return val.NoneVal()
	}))

	// Properties on _SSLContext
	makeCtxProp := func(name string, getter func(st *sslContextState) val.Value, setter func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool) {
		setFn := val.NoneVal()
		if setter != nil {
			setFn = val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
				if len(args) < 2 {
					ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '"+name+"' setter requires value"))
					return val.NoneVal()
				}
				st, ok := getContextState(ctx, args[0])
				if !ok {
					return val.NoneVal()
				}
				setter(ctx, st, args[1])
				return val.NoneVal()
			})
		}
		getFn := val.NewBuiltinFuncVal(name, func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
			if len(args) < 1 {
				ctx.Raise(val.NewException(val.TypeErrorType, "descriptor '"+name+"' getter requires self"))
				return val.NoneVal()
			}
			st, ok := getContextState(ctx, args[0])
			if !ok {
				return val.NoneVal()
			}
			return getter(st)
		})
		sslContextTypeDict.Set(val.InternString(name), val.NewPropertyVal(getFn, setFn, val.NoneVal()))
	}

	makeCtxProp("protocol", func(st *sslContextState) val.Value { return val.Int64Val(int64(st.protocol)) }, nil)
	makeCtxProp("check_hostname",
		func(st *sslContextState) val.Value { return val.BoolVal(st.checkHostname) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			st.checkHostname = v.IsTruthy()
			return true
		},
	)
	makeCtxProp("verify_mode",
		func(st *sslContextState) val.Value { return val.Int64Val(int64(st.verifyMode)) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			n, ok := socketInt64(ctx, v, "verify_mode")
			if !ok {
				return false
			}
			st.verifyMode = int(n)
			return true
		},
	)
	makeCtxProp("options",
		func(st *sslContextState) val.Value { return val.Int64Val(st.options) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			n, ok := socketInt64(ctx, v, "options")
			if !ok {
				return false
			}
			st.options = n
			return true
		},
	)
	makeCtxProp("verify_flags",
		func(st *sslContextState) val.Value { return val.Int64Val(st.verifyFlags) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			n, ok := socketInt64(ctx, v, "verify_flags")
			if !ok {
				return false
			}
			st.verifyFlags = n
			return true
		},
	)
	makeCtxProp("minimum_version",
		func(st *sslContextState) val.Value { return val.Int64Val(int64(st.minVersion)) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			n, ok := socketInt64(ctx, v, "minimum_version")
			if !ok {
				return false
			}
			if !sslCheckVersion(int(n)) {
				ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("Unsupported TLS/SSL version 0x%x", n)))
				return false
			}
			st.minVersion = int(n)
			return true
		},
	)
	makeCtxProp("maximum_version",
		func(st *sslContextState) val.Value { return val.Int64Val(int64(st.maxVersion)) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			n, ok := socketInt64(ctx, v, "maximum_version")
			if !ok {
				return false
			}
			if !sslCheckVersion(int(n)) {
				ctx.Raise(val.NewException(val.ValueErrorType, fmt.Sprintf("Unsupported TLS/SSL version 0x%x", n)))
				return false
			}
			st.maxVersion = int(n)
			return true
		},
	)
	makeCtxProp("_host_flags",
		func(st *sslContextState) val.Value { return val.Int64Val(st.hostFlags) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			n, ok := socketInt64(ctx, v, "_host_flags")
			if !ok {
				return false
			}
			st.hostFlags = n
			return true
		},
	)
	makeCtxProp("hostname_checks_common_name",
		func(st *sslContextState) val.Value { return val.BoolVal((st.hostFlags & 0x20) == 0) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			if v.IsTruthy() {
				st.hostFlags &^= 0x20
			} else {
				st.hostFlags |= 0x20
			}
			return true
		},
	)
	makeCtxProp("keylog_filename",
		func(st *sslContextState) val.Value {
			if st.keylogFilename == "" {
				return val.NoneVal()
			}
			return val.NewStringVal(st.keylogFilename)
		},
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool {
			if v.IsNone() {
				st.keylogFilename = ""
			} else {
				st.keylogFilename = v.AsString()
			}
			return true
		},
	)

	makeCtxProp("post_handshake_auth",
		func(st *sslContextState) val.Value { return val.BoolVal(false) },
		func(ctx *val.ExecContext, st *sslContextState, v val.Value) bool { return true },
	)

	// _SSLContext methods
	sslContextTypeDict.Set(val.InternString("load_cert_chain"), val.NewBuiltinFuncVal("load_cert_chain", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "load_cert_chain() takes at least 1 argument"))
			return val.NoneVal()
		}
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		certfile := args[1].AsString()
		keyfile := certfile
		if len(args) > 2 && !args[2].IsNone() {
			keyfile = args[2].AsString()
		}
		cert, err := tls.LoadX509KeyPair(certfile, keyfile)
		if err != nil {
			return sslRaiseSSLError(ctx, sslErrorType, "TLS_ERROR", err.Error())
		}
		st.certificates = append(st.certificates, cert)
		return val.NoneVal()
	}))

	sslContextTypeDict.Set(val.InternString("load_verify_locations"), val.NewBuiltinFuncVal("load_verify_locations", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if st.certPool == nil {
			st.certPool = x509.NewCertPool()
		}
		var cafile, cadata string
		if len(args) > 1 && !args[1].IsNone() {
			cafile = args[1].AsString()
		}
		if len(args) > 3 && !args[3].IsNone() {
			if args[3].IsBytes() {
				cadata = string(args[3].AsBytes().Data)
			} else {
				cadata = args[3].AsString()
			}
		}
		if cafile != "" {
			pemData, err := os.ReadFile(cafile)
			if err != nil {
				return sslRaiseSSLError(ctx, sslErrorType, "TLS_ERROR", err.Error())
			}
			st.certPool.AppendCertsFromPEM(pemData)
		}
		if cadata != "" {
			st.certPool.AppendCertsFromPEM([]byte(cadata))
		}
		return val.NoneVal()
	}))

	sslContextTypeDict.Set(val.InternString("set_default_verify_paths"), val.NewBuiltinFuncVal("set_default_verify_paths", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		pool, err := x509.SystemCertPool()
		if err == nil && pool != nil {
			st.certPool = pool
		} else if st.certPool == nil {
			st.certPool = x509.NewCertPool()
		}
		return val.NoneVal()
	}))

	sslContextTypeDict.Set(val.InternString("_set_alpn_protocols"), val.NewBuiltinFuncVal("_set_alpn_protocols", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "_set_alpn_protocols() takes 1 argument"))
			return val.NoneVal()
		}
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.alpnProtocols = nil
		appendProto := func(s string) {
			if s != "" {
				st.alpnProtocols = append(st.alpnProtocols, s)
			}
		}
		switch {
		case args[1].IsList():
			for _, item := range args[1].AsList().Items {
				appendProto(item.AsString())
			}
		case args[1].IsTuple():
			for _, item := range args[1].AsTuple().Items {
				appendProto(item.AsString())
			}
		case args[1].IsBytes() || args[1].IsByteArray():
			var wire []byte
			if args[1].IsBytes() {
				wire = args[1].AsBytes().Data
			} else {
				wire = args[1].AsByteArray().Data
			}
			// Length-prefixed wire format from ssl.py set_alpn_protocols.
			for len(wire) > 0 {
				n := int(wire[0])
				wire = wire[1:]
				if n == 0 || n > len(wire) {
					return sslRaiseSSLError(ctx, sslErrorType, "TLS_ERROR", "invalid ALPN protocols")
				}
				appendProto(string(wire[:n]))
				wire = wire[n:]
			}
		}
		return val.NoneVal()
	}))

	sslContextTypeDict.Set(val.InternString("set_ciphers"), val.NewBuiltinFuncVal("set_ciphers", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_ciphers() takes 1 argument"))
			return val.NoneVal()
		}
		cipherStr := args[1].AsString()
		selected := map[string]bool{}
		for token := range strings.SplitSeq(cipherStr, ":") {
			token = strings.TrimSpace(token)
			if token == "" || strings.HasPrefix(token, "@") {
				continue
			}
			exclude := false
			if strings.HasPrefix(token, "!") || strings.HasPrefix(token, "-") {
				exclude = true
				token = token[1:]
			}
			matched := map[string]bool{}
			if info := sslFindCipher(token); info != nil && !info.tls13 {
				matched[info.opensslName] = true
			} else {
				// Keyword or '+' combination (every part must match).
				parts := strings.Split(token, "+")
				up := make([]string, 0, len(parts))
				for _, p := range parts {
					up = append(up, strings.ToUpper(strings.TrimSpace(p)))
				}
				for i := range sslCipherTable {
					c := &sslCipherTable[i]
					if c.tls13 {
						continue
					}
					hit := true
					for _, p := range up {
						if p == "" {
							hit = false
							break
						}
						if sslFindCipher(p) != nil {
							if c.opensslName != p {
								hit = false
								break
							}
							continue
						}
						if !sslCipherKeywordMatch(c, p) {
							hit = false
							break
						}
					}
					if hit {
						matched[c.opensslName] = true
					}
				}
			}
			for name := range matched {
				if exclude {
					delete(selected, name)
				} else {
					selected[name] = true
				}
			}
		}
		if len(selected) == 0 {
			return sslRaiseSSLError(ctx, sslErrorType, "NO_CIPHER_MATCH", "No cipher can be selected.")
		}
		st.ciphers = cipherStr
		st.cipherNames = st.cipherNames[:0]
		st.cipherIDs = st.cipherIDs[:0]
		for i := range sslCipherTable {
			c := &sslCipherTable[i]
			if c.tls13 || !selected[c.opensslName] {
				continue
			}
			st.cipherNames = append(st.cipherNames, c.opensslName)
			if c.goID != 0 {
				st.cipherIDs = append(st.cipherIDs, c.goID)
			}
		}
		st.ciphersSet = true
		return val.NoneVal()
	}))

	// sslCipherDict renders one cipher entry in CPython get_ciphers() shape.
	sslCipherDict := func(c *sslCipherInfo) val.Value {
		d := val.NewDictVal(11).AsDict()
		d.Set(val.InternString("id"), val.Int64Val(int64(0x03000000|uint32(c.opensslID))))
		d.Set(val.InternString("name"), val.NewStringVal(c.opensslName))
		d.Set(val.InternString("protocol"), val.NewStringVal(c.protocol))
		d.Set(val.InternString("description"), val.NewStringVal(sslCipherDescription(c)))
		d.Set(val.InternString("strength_bits"), val.Int64Val(int64(c.strengthBits)))
		d.Set(val.InternString("alg_bits"), val.Int64Val(int64(c.algBits)))
		d.Set(val.InternString("aead"), val.BoolVal(c.aead))
		d.Set(val.InternString("symmetric"), val.NewStringVal(c.symmetric))
		if c.digest == "" {
			d.Set(val.InternString("digest"), val.NoneVal())
		} else {
			d.Set(val.InternString("digest"), val.NewStringVal(c.digest))
		}
		d.Set(val.InternString("kea"), val.NewStringVal(c.kea))
		d.Set(val.InternString("auth"), val.NewStringVal(c.auth))
		return val.ObjectVal(&d.Header)
	}

	sslContextTypeDict.Set(val.InternString("get_ciphers"), val.NewBuiltinFuncVal("get_ciphers", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		var out []val.Value
		if st.suites13Set {
			for _, id := range st.suites13 {
				for i := range sslCipherTable {
					c := &sslCipherTable[i]
					if c.tls13 && c.opensslID == id {
						out = append(out, sslCipherDict(c))
					}
				}
			}
		} else {
			for i := range sslCipherTable {
				c := &sslCipherTable[i]
				if c.tls13 && c.inDefault {
					out = append(out, sslCipherDict(c))
				}
			}
		}
		if st.ciphersSet {
			want := map[string]bool{}
			for _, n := range st.cipherNames {
				want[n] = true
			}
			for i := range sslCipherTable {
				c := &sslCipherTable[i]
				if !c.tls13 && want[c.opensslName] {
					out = append(out, sslCipherDict(c))
				}
			}
		} else {
			for i := range sslCipherTable {
				c := &sslCipherTable[i]
				if !c.tls13 && c.inDefault {
					out = append(out, sslCipherDict(c))
				}
			}
		}
		return val.NewListVal(out...)
	}))

	sslContextTypeDict.Set(val.InternString("set_ciphersuites"), val.NewBuiltinFuncVal("set_ciphersuites", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_ciphersuites() takes 1 argument"))
			return val.NoneVal()
		}
		// TLS 1.3 suites only: validated and stored for get_ciphers parity;
		// they are never passed to tls.Config.CipherSuites (Go ignores them).
		suiteStr := args[1].AsString()
		var ids []uint16
		if strings.TrimSpace(suiteStr) != "" {
			for token := range strings.SplitSeq(suiteStr, ":") {
				token = strings.TrimSpace(token)
				if token == "" {
					continue
				}
				info := sslFindCipher(token)
				if info == nil || !info.tls13 {
					return sslRaiseSSLError(ctx, sslErrorType, "NO_CIPHER_MATCH", "No cipher suite can be selected.")
				}
				ids = append(ids, info.opensslID)
			}
			if len(ids) == 0 {
				return sslRaiseSSLError(ctx, sslErrorType, "NO_CIPHER_MATCH", "No cipher suite can be selected.")
			}
		}
		st.suites13 = ids
		st.suites13Set = true
		return val.NoneVal()
	}))

	sslContextTypeDict.Set(val.InternString("set_groups"), val.NewBuiltinFuncVal("set_groups", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		if len(args) < 2 {
			ctx.Raise(val.NewException(val.TypeErrorType, "set_groups() takes 1 argument"))
			return val.NoneVal()
		}
		var names []string
		var ids []tls.CurveID
		for token := range strings.SplitSeq(args[1].AsString(), ":") {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			id, canon, found := sslFindGroup(token)
			if !found {
				return sslRaiseSSLError(ctx, sslErrorType, "TLS_ERROR", "unrecognized group")
			}
			names = append(names, canon)
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return sslRaiseSSLError(ctx, sslErrorType, "TLS_ERROR", "unrecognized group")
		}
		st.curveNames = names
		st.curveIDs = ids
		st.groupsSet = true
		return val.NoneVal()
	}))

	sslContextTypeDict.Set(val.InternString("get_groups"), val.NewBuiltinFuncVal("get_groups", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		names := sslDefaultGroups
		if st.groupsSet {
			names = st.curveNames
		}
		var out []val.Value
		for _, n := range names {
			out = append(out, val.NewStringVal(n))
		}
		return val.NewListVal(out...)
	}))

	sslContextTypeDict.Set(val.InternString("get_ca_certs"), val.NewBuiltinFuncVal("get_ca_certs", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewListVal()
	}))

	// socketConn implements net.Conn on top of our socket fd and state
	createSocketConn := func(fd int) net.Conn {
		var st *socketState
		if val, ok := socketRegistry.Load(fd); ok {
			st = val.(*socketState)
		}
		// No *os.File is created here: the descriptor belongs to the Python
		// socket object, and a wrapper would close it when the connection is
		// finalized, recycling a number other code may already be using.
		return &netSocketConn{fd: fd, st: st}
	}

	// _wrap_socket(sock, server_side, server_hostname=None, owner=None, session=None)
	sslContextTypeDict.Set(val.InternString("_wrap_socket"), val.NewBuiltinFuncVal("_wrap_socket", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		if len(args) < 3 {
			ctx.Raise(val.NewException(val.TypeErrorType, "_wrap_socket() takes at least 2 arguments"))
			return val.NoneVal()
		}
		ctxState, ok := getContextState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		sock := args[1]
		serverSide := args[2].IsTruthy()
		serverHostname := ""
		if len(args) > 3 && !args[3].IsNone() {
			serverHostname = args[3].AsString()
		}

		fdVal, _, ok := sock.Type().LookupMRO(val.InternString("fileno"))
		if !ok {
			ctx.Raise(val.NewException(val.TypeErrorType, "sock must have fileno()"))
			return val.NoneVal()
		}
		fdRes := ctx.Invoke1(fdVal, sock)
		if ctx.HasException() {
			return val.NoneVal()
		}
		fd64, ok := socketInt64(ctx, fdRes, "fileno")
		if !ok {
			return val.NoneVal()
		}
		fd := int(fd64)

		netConn := createSocketConn(fd)

		minVersion := sslTLSVersion(ctxState.minVersion)
		maxVersion := sslTLSVersion(ctxState.maxVersion)
		if minVersion != 0 && maxVersion != 0 && minVersion > maxVersion {
			return sslRaiseSSLError(ctx, sslErrorType, "NO_PROTOCOLS_AVAILABLE", "no protocols available")
		}

		tlsConfig := &tls.Config{
			NextProtos:   append([]string(nil), ctxState.alpnProtocols...),
			Certificates: ctxState.certificates,
			RootCAs:      ctxState.certPool,
			ClientCAs:    ctxState.certPool,
			MinVersion:   minVersion,
			MaxVersion:   maxVersion,
		}
		// Only TLS 1.0-1.2 suites go to tls.Config.CipherSuites; Go ignores
		// TLS 1.3 entries there, so validated TLS 1.3 selections are kept in
		// context state for get_ciphers() parity only.
		for _, id := range ctxState.cipherIDs {
			if id>>8 != 0x13 {
				tlsConfig.CipherSuites = append(tlsConfig.CipherSuites, id)
			}
		}
		if ctxState.groupsSet {
			tlsConfig.CurvePreferences = append([]tls.CurveID(nil), ctxState.curveIDs...)
		}
		if ctxState.keylogFilename != "" {
			if kf, err := os.OpenFile(ctxState.keylogFilename, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
				tlsConfig.KeyLogWriter = kf
			}
		}

		var tlsConn *tls.Conn
		if serverSide {
			switch ctxState.verifyMode {
			case 2: // CERT_REQUIRED
				tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
			case 1: // CERT_OPTIONAL
				tlsConfig.ClientAuth = tls.VerifyClientCertIfGiven
			}
			tlsConn = tls.Server(netConn, tlsConfig)
		} else {
			if ctxState.verifyMode == 0 { // CERT_NONE
				// The only branch that skips verification.
				tlsConfig.InsecureSkipVerify = true
			} else {
				name := serverHostname
				if name == "" {
					// Go requires a non-empty ServerName whenever
					// verification is enabled; fall back to the peer IP.
					if sa, err := syscall.Getpeername(fd); err == nil {
						switch a := sa.(type) {
						case *syscall.SockaddrInet4:
							name = net.IP(a.Addr[:]).String()
						case *syscall.SockaddrInet6:
							name = net.IP(a.Addr[:]).String()
						}
					}
				}
				tlsConfig.ServerName = name
				// Always verify the chain, even when hostname checking is
				// off (DNSName omitted). Never bypassed.
				tlsConfig.VerifyConnection = sslVerifyChainFunc(ctxState.certPool)
			}
			tlsConn = tls.Client(netConn, tlsConfig)
		}

		sockState := &sslSocketState{
			tlsConn:        tlsConn,
			rawSock:        sock,
			fd:             fd,
			serverSide:     serverSide,
			serverHostname: serverHostname,
			ctxState:       ctxState,
		}

		inst := val.NewInstanceOfType(sslSocketType)
		sslSocketMap.Store(inst.AsInstance(), sockState)
		inst.AsInstance().SetAttr(val.InternString("context"), args[0])
		inst.AsInstance().SetAttr(val.InternString("server_side"), val.BoolVal(serverSide))
		if serverHostname != "" {
			inst.AsInstance().SetAttr(val.InternString("server_hostname"), val.NewStringVal(serverHostname))
		} else {
			inst.AsInstance().SetAttr(val.InternString("server_hostname"), val.NoneVal())
		}
		inst.AsInstance().SetAttr(val.InternString("session"), val.NoneVal())
		inst.AsInstance().SetAttr(val.InternString("session_reused"), val.BoolVal(false))
		return inst
	}))

	// _wrap_bio is intentionally unsupported: bridging two MemoryBIOs would
	// need a concurrent pump and net.Pipe risks deadlock in one goroutine.
	sslContextTypeDict.Set(val.InternString("_wrap_bio"), val.NewBuiltinFuncVal("_wrap_bio", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		ctx.Raise(val.NewException(val.NotImplementedErrorType, "SSLContext.wrap_bio() is not supported"))
		return val.NoneVal()
	}))

	// _SSLSocket methods
	sslSocketTypeDict.Set(val.InternString("do_handshake"), val.NewBuiltinFuncVal("do_handshake", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if !st.handshakeDone {
			st.mu.Unlock()
			okHs := doTLSHandshake(ctx, st.tlsConn)
			st.mu.Lock()
			if !okHs {
				return val.NoneVal()
			}
			st.handshakeDone = true
		}
		return val.NoneVal()
	}))

	sslSocketTypeDict.Set(val.InternString("read"), val.NewBuiltinFuncVal("read", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		if !st.handshakeDone {
			st.mu.Unlock()
			hsOK := doTLSHandshake(ctx, st.tlsConn)
			if !hsOK {
				return val.NoneVal()
			}
			st.mu.Lock()
			st.handshakeDone = true
		}
		st.mu.Unlock()

		n := 1024
		if len(args) > 1 && !args[1].IsNone() {
			n64, ok := socketInt64(ctx, args[1], "length")
			if !ok {
				return val.NoneVal()
			}
			n = int(n64)
		}
		if n < 0 {
			n = 0
		}

		if len(args) > 2 && !args[2].IsNone() {
			// read into buffer
			var target []byte
			if args[2].IsByteArray() {
				target = args[2].AsByteArray().Data
			} else if args[2].IsMemoryView() {
				target = args[2].AsMemoryView().Buf
			}
			readN, err := st.tlsConn.Read(target)
			if err != nil && err != io.EOF {
				typ, reason := sslClassifyHandshakeError(err, sslCertVerificationErrorType, sslErrorType)
				return sslRaiseSSLError(ctx, typ, reason, err.Error())
			}
			return val.Int64Val(int64(readN))
		}

		buf := make([]byte, n)
		readN, err := st.tlsConn.Read(buf)
		if err != nil && err != io.EOF {
			typ, reason := sslClassifyHandshakeError(err, sslCertVerificationErrorType, sslErrorType)
			return sslRaiseSSLError(ctx, typ, reason, err.Error())
		}
		return val.NewBytesVal(buf[:readN])
	}))

	sslSocketTypeDict.Set(val.InternString("write"), val.NewBuiltinFuncVal("write", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		if !st.handshakeDone {
			st.mu.Unlock()
			hsOK := doTLSHandshake(ctx, st.tlsConn)
			if !hsOK {
				return val.NoneVal()
			}
			st.mu.Lock()
			st.handshakeDone = true
		}
		st.mu.Unlock()

		var data []byte
		if len(args) > 1 {
			switch {
			case args[1].IsBytes():
				data = args[1].AsBytes().Data
			case args[1].IsByteArray():
				data = args[1].AsByteArray().Data
			case args[1].IsMemoryView():
				data = args[1].AsMemoryView().Buf
			default:
				data = []byte(args[1].AsString())
			}
		}

		writtenN, err := st.tlsConn.Write(data)
		if err != nil {
			typ, reason := sslClassifyHandshakeError(err, sslCertVerificationErrorType, sslErrorType)
			return sslRaiseSSLError(ctx, typ, reason, err.Error())
		}
		return val.Int64Val(int64(writtenN))
	}))

	sslSocketTypeDict.Set(val.InternString("cipher"), val.NewBuiltinFuncVal("cipher", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		cs := st.tlsConn.ConnectionState()
		cName := tls.CipherSuiteName(cs.CipherSuite)
		if cName == "" {
			cName = "TLS_AES_128_GCM_SHA256"
		}
		vName := "TLSv1.3"
		if cs.Version == tls.VersionTLS12 {
			vName = "TLSv1.2"
		}
		return val.NewTupleVal(
			val.NewStringVal(cName),
			val.NewStringVal(vName),
			val.Int64Val(128),
		)
	}))

	sslSocketTypeDict.Set(val.InternString("version"), val.NewBuiltinFuncVal("version", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		cs := st.tlsConn.ConnectionState()
		if cs.Version == tls.VersionTLS12 {
			return val.NewStringVal("TLSv1.2")
		}
		return val.NewStringVal("TLSv1.3")
	}))

	sslSocketTypeDict.Set(val.InternString("selected_alpn_protocol"), val.NewBuiltinFuncVal("selected_alpn_protocol", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		proto := st.tlsConn.ConnectionState().NegotiatedProtocol
		if proto == "" {
			return val.NoneVal()
		}
		return val.NewStringVal(proto)
	}))

	sslSocketTypeDict.Set(val.InternString("getpeercert"), val.NewBuiltinFuncVal("getpeercert", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		binaryForm := len(args) > 1 && args[1].IsTruthy()
		certs := st.tlsConn.ConnectionState().PeerCertificates
		if len(certs) == 0 {
			if binaryForm {
				return val.NoneVal()
			}
			return val.NewDictVal(0)
		}
		leaf := certs[0]
		if binaryForm {
			return val.NewBytesVal(leaf.Raw)
		}

		d := val.NewDictVal(8).AsDict()
		d.Set(val.InternString("version"), val.Int64Val(int64(leaf.Version)))
		d.Set(val.InternString("serialNumber"), val.NewStringVal(fmt.Sprintf("%X", leaf.SerialNumber)))
		d.Set(val.InternString("notBefore"), val.NewStringVal(leaf.NotBefore.Format("Jan 2 15:04:05 2006 GMT")))
		d.Set(val.InternString("notAfter"), val.NewStringVal(leaf.NotAfter.Format("Jan 2 15:04:05 2006 GMT")))

		subjTuple := val.NewTupleVal(
			val.NewTupleVal(val.NewTupleVal(val.NewStringVal("commonName"), val.NewStringVal(leaf.Subject.CommonName))),
		)
		d.Set(val.InternString("subject"), subjTuple)

		issuerTuple := val.NewTupleVal(
			val.NewTupleVal(val.NewTupleVal(val.NewStringVal("commonName"), val.NewStringVal(leaf.Issuer.CommonName))),
		)
		d.Set(val.InternString("issuer"), issuerTuple)

		var sans []val.Value
		for _, name := range leaf.DNSNames {
			sans = append(sans, val.NewTupleVal(val.NewStringVal("DNS"), val.NewStringVal(name)))
		}
		for _, ip := range leaf.IPAddresses {
			sans = append(sans, val.NewTupleVal(val.NewStringVal("IP Address"), val.NewStringVal(ip.String())))
		}
		d.Set(val.InternString("subjectAltName"), val.NewTupleVal(sans...))

		return val.ObjectVal(&d.Header)
	}))

	sslSocketTypeDict.Set(val.InternString("shutdown"), val.NewBuiltinFuncVal("shutdown", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		if !st.closed {
			st.closed = true
			_ = st.tlsConn.CloseWrite()
		}
		return st.rawSock
	}))

	sslSocketTypeDict.Set(val.InternString("unwrap"), val.NewBuiltinFuncVal("unwrap", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		st, ok := getSSLSocketState(ctx, args[0])
		if !ok {
			return val.NoneVal()
		}
		return st.rawSock
	}))

	sslSocketTypeDict.Set(val.InternString("pending"), val.NewBuiltinFuncVal("pending", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.Int64Val(0)
	}))

	sslSocketTypeDict.Set(val.InternString("get_verified_chain"), val.NewBuiltinFuncVal("get_verified_chain", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewListVal()
	}))

	sslSocketTypeDict.Set(val.InternString("get_unverified_chain"), val.NewBuiltinFuncVal("get_unverified_chain", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NewListVal()
	}))

	sslSocketTypeDict.Set(val.InternString("uses_ktls_for_send"), val.NewBuiltinFuncVal("uses_ktls_for_send", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.BoolVal(false)
	}))

	sslSocketTypeDict.Set(val.InternString("get_channel_binding"), val.NewBuiltinFuncVal("get_channel_binding", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	sslSocketTypeDict.Set(val.InternString("verify_client_post_handshake"), val.NewBuiltinFuncVal("verify_client_post_handshake", func(ctx *val.ExecContext, callable val.Value, args []val.Value, kwnames []val.Value) val.Value {
		return val.NoneVal()
	}))

	_ = bytes.Compare
	return modVal
}

// netSocketConn implements net.Conn using the underlying socket fd
type netSocketConn struct {
	fd int
	st *socketState
}

func (c *netSocketConn) Read(b []byte) (n int, err error) {
	for {
		n, err := syscall.Read(c.fd, b)
		if err == nil {
			return n, nil
		}
		if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
			if c.st != nil && c.st.timeout == 0 {
				return 0, syscall.EWOULDBLOCK
			}
			timeout := 30.0
			if c.st != nil && c.st.timeout > 0 {
				timeout = c.st.timeout
			}
			dur := time.Duration(timeout * float64(time.Second))
			tv := unix.NsecToTimeval(dur.Nanoseconds())
			var rSet unix.FdSet
			rSet.Bits[c.fd/64] |= 1 << (uint(c.fd) % 64)
			sn, sErr := unix.Select(c.fd+1, &rSet, nil, nil, &tv)
			if sErr != nil {
				return 0, sErr
			}
			if sn == 0 {
				return 0, syscall.ETIMEDOUT
			}
			continue
		}
		return 0, err
	}
}

func (c *netSocketConn) Write(b []byte) (n int, err error) {
	total := 0
	for len(b) > 0 {
		written, err := syscall.Write(c.fd, b)
		if err == nil {
			total += written
			b = b[written:]
			continue
		}
		if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
			if c.st != nil && c.st.timeout == 0 {
				return total, syscall.EWOULDBLOCK
			}
			timeout := 30.0
			if c.st != nil && c.st.timeout > 0 {
				timeout = c.st.timeout
			}
			dur := time.Duration(timeout * float64(time.Second))
			tv := unix.NsecToTimeval(dur.Nanoseconds())
			var wSet unix.FdSet
			wSet.Bits[c.fd/64] |= 1 << (uint(c.fd) % 64)
			sn, sErr := unix.Select(c.fd+1, nil, &wSet, nil, &tv)
			if sErr != nil {
				return total, sErr
			}
			if sn == 0 {
				return total, syscall.ETIMEDOUT
			}
			continue
		}
		return total, err
	}
	return total, nil
}

func (c *netSocketConn) Close() error {
	return nil
}

func (c *netSocketConn) LocalAddr() net.Addr {
	sa, _ := syscall.Getsockname(c.fd)
	if a, ok := sa.(*syscall.SockaddrInet4); ok {
		return &net.TCPAddr{IP: net.IP(a.Addr[:]), Port: a.Port}
	}
	return &net.TCPAddr{}
}

func (c *netSocketConn) RemoteAddr() net.Addr {
	sa, _ := syscall.Getpeername(c.fd)
	if a, ok := sa.(*syscall.SockaddrInet4); ok {
		return &net.TCPAddr{IP: net.IP(a.Addr[:]), Port: a.Port}
	}
	return &net.TCPAddr{}
}

func (c *netSocketConn) SetDeadline(t time.Time) error      { return nil }
func (c *netSocketConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *netSocketConn) SetWriteDeadline(t time.Time) error { return nil }
