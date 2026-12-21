package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRecordSize = 4096
	defaultTTLSeconds = 86400
	requestTimeout    = 10 * time.Second
	maxPayloadBytes   = 3800
	maxResponseBytes  = 4096
)

var (
	// ErrDisabled is returned when VAPID credentials are not configured.
	ErrDisabled = errors.New("webpush: VAPID configuration is missing")
	// ErrSubscriptionExpired indicates the push service responded with 404 or 410.
	ErrSubscriptionExpired = errors.New("webpush: subscription expired")
	// ErrInvalidEndpoint indicates the subscription endpoint URL is unsafe or malformed.
	ErrInvalidEndpoint = errors.New("webpush: invalid endpoint")
	// ErrInvalidKey indicates p256dh or auth key material is malformed.
	ErrInvalidKey = errors.New("webpush: invalid subscription key")

	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// Config holds VAPID settings for Web Push delivery (RFC 8292).
type Config struct {
	PublicKey  string
	PrivateKey string
	Subject    string
}

// Subscription represents a browser PushSubscription stored for a user.
type Subscription struct {
	Endpoint string
	P256DH   string
	Auth     string
}

// Message is the JSON notification payload sent inside the encrypted body.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag,omitempty"`
}

// Sender encrypts (RFC 8291 aes128gcm) and delivers Web Push payloads using VAPID (RFC 8292).
type Sender struct {
	vapidPublicRaw string
	vapidPrivate   *ecdsa.PrivateKey
	subject        string
	httpClient     *http.Client
	allowTestURL   bool
	now            func() time.Time
}

// LoadConfigFromEnv reads VAPID configuration from environment variables.
func LoadConfigFromEnv() Config {
	return Config{
		PublicKey:  strings.TrimSpace(os.Getenv("WEB_PUSH_VAPID_PUBLIC_KEY")),
		PrivateKey: strings.TrimSpace(os.Getenv("WEB_PUSH_VAPID_PRIVATE_KEY")),
		Subject:    strings.TrimSpace(os.Getenv("WEB_PUSH_VAPID_SUBJECT")),
	}
}

// NewSenderFromEnv returns a configured Sender or nil if VAPID env vars are unset.
// When any variable is partially set or invalid, an error is returned.
func NewSenderFromEnv() (*Sender, error) {
	cfg := LoadConfigFromEnv()
	if cfg.PublicKey == "" && cfg.PrivateKey == "" && cfg.Subject == "" {
		return nil, nil
	}
	return NewSender(cfg)
}

// NewSender validates VAPID key material and builds an SSRF-safe Sender.
func NewSender(cfg Config) (*Sender, error) {
	if cfg.PublicKey == "" || cfg.PrivateKey == "" || cfg.Subject == "" {
		return nil, ErrDisabled
	}
	if !strings.HasPrefix(cfg.Subject, "mailto:") && !strings.HasPrefix(cfg.Subject, "https://") {
		return nil, errors.New("webpush: subject must start with mailto: or https://")
	}
	pubBytes, err := decodeBase64URL(cfg.PublicKey)
	if err != nil || len(pubBytes) != 65 || pubBytes[0] != 0x04 {
		return nil, errors.New("webpush: invalid VAPID public key")
	}
	privBytes, err := decodeBase64URL(cfg.PrivateKey)
	if err != nil || len(privBytes) != 32 {
		return nil, errors.New("webpush: invalid VAPID private key")
	}
	curve := elliptic.P256()
	ecdhPriv, err := ecdh.P256().NewPrivateKey(privBytes)
	if err != nil {
		return nil, errors.New("webpush: invalid VAPID private scalar")
	}
	derivedPub := ecdhPriv.PublicKey().Bytes()
	if !bytes.Equal(derivedPub, pubBytes) {
		return nil, errors.New("webpush: VAPID public key does not match private key")
	}
	x := new(big.Int).SetBytes(pubBytes[1:33])
	y := new(big.Int).SetBytes(pubBytes[33:65])
	d := new(big.Int).SetBytes(privBytes)
	priv := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y},
		D:         d,
	}

	return &Sender{
		vapidPublicRaw: base64.RawURLEncoding.EncodeToString(pubBytes),
		vapidPrivate:   priv,
		subject:        cfg.Subject,
		httpClient:     newSafeHTTPClient(),
		now:            time.Now,
	}, nil
}

// PublicKey returns the base64url-encoded uncompressed VAPID public key.
func (s *Sender) PublicKey() string {
	if s == nil {
		return ""
	}
	return s.vapidPublicRaw
}

// Enabled reports whether the sender is ready to dispatch push messages.
func (s *Sender) Enabled() bool {
	return s != nil && s.vapidPrivate != nil && s.vapidPublicRaw != ""
}

// ValidateSubscription checks endpoint URL safety and subscription key encodings.
func ValidateSubscription(sub Subscription) error {
	if _, err := ValidateEndpoint(sub.Endpoint); err != nil {
		return err
	}
	pub, err := decodeBase64URL(sub.P256DH)
	if err != nil || len(pub) != 65 || pub[0] != 0x04 {
		return ErrInvalidKey
	}
	if _, err := ecdh.P256().NewPublicKey(pub); err != nil {
		return ErrInvalidKey
	}
	auth, err := decodeBase64URL(sub.Auth)
	if err != nil || len(auth) != 16 {
		return ErrInvalidKey
	}
	return nil
}

// ValidateEndpoint validates that a push endpoint uses HTTPS on a public host.
func ValidateEndpoint(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return nil, ErrInvalidEndpoint
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, ErrInvalidEndpoint
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, ErrInvalidEndpoint
	}
	if port := u.Port(); port != "" && port != "443" {
		return nil, ErrInvalidEndpoint
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !isPublicIP(addr) {
			return nil, ErrInvalidEndpoint
		}
	}
	return u, nil
}

// Send encrypts msg and sends it to the subscriber endpoint.
func (s *Sender) Send(ctx context.Context, sub Subscription, msg Message) (int, error) {
	if !s.Enabled() {
		return 0, ErrDisabled
	}
	var parsed *url.URL
	var err error
	if s.allowTestURL {
		parsed, err = url.Parse(sub.Endpoint)
	} else {
		parsed, err = ValidateEndpoint(sub.Endpoint)
	}
	if err != nil || parsed == nil || parsed.Host == "" {
		return 0, ErrInvalidEndpoint
	}

	payload, err := json.Marshal(msg)
	if err != nil {
		return 0, err
	}
	if len(payload) > maxPayloadBytes {
		return 0, fmt.Errorf("webpush: payload exceeds %d bytes", maxPayloadBytes)
	}

	body, err := EncryptPayload(payload, sub.P256DH, sub.Auth)
	if err != nil {
		return 0, err
	}

	audience := parsed.Scheme + "://" + parsed.Host
	jwt, err := s.signVAPIDJWT(audience, s.now().UTC().Add(12*time.Hour))
	if err != nil {
		return 0, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(defaultTTLSeconds))
	req.Header.Set("Urgency", "normal")
	req.Header.Set("Authorization", fmt.Sprintf("vapid t=%s, k=%s", jwt, s.vapidPublicRaw))

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("webpush: delivery failed: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return resp.StatusCode, ErrSubscriptionExpired
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("webpush: push service returned status %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// EncryptPayload encrypts plaintext per RFC 8291 (aes128gcm).
func EncryptPayload(plaintext []byte, uaPubB64, authB64 string) ([]byte, error) {
	uaPubBytes, err := decodeBase64URL(uaPubB64)
	if err != nil || len(uaPubBytes) != 65 || uaPubBytes[0] != 0x04 {
		return nil, ErrInvalidKey
	}
	authSecret, err := decodeBase64URL(authB64)
	if err != nil || len(authSecret) != 16 {
		return nil, ErrInvalidKey
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPubBytes)
	if err != nil {
		return nil, ErrInvalidKey
	}

	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	return encryptWithKeys(plaintext, uaPub, authSecret, asPriv, salt)
}

func encryptWithKeys(plaintext []byte, uaPub *ecdh.PublicKey, authSecret []byte, asPriv *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	ecdhSecret, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	asPubBytes := asPriv.PublicKey().Bytes()
	uaPubBytes := uaPub.Bytes()

	cek, nonce := deriveContentKeys(ecdhSecret, authSecret, uaPubBytes, asPubBytes, salt)
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	// Single final record delimiter (0x02) per RFC 8188 Section 2.
	record := make([]byte, len(plaintext)+1)
	copy(record, plaintext)
	record[len(plaintext)] = 0x02

	ciphertext := gcm.Seal(nil, nonce, record, nil)

	// Header: salt(16) || rs(4) || idlen(1=65) || as_public(65) || ciphertext
	out := make([]byte, 0, 16+4+1+len(asPubBytes)+len(ciphertext))
	out = append(out, salt...)
	var rs [4]byte
	binary.BigEndian.PutUint32(rs[:], defaultRecordSize)
	out = append(out, rs[:]...)
	out = append(out, byte(len(asPubBytes)))
	out = append(out, asPubBytes...)
	out = append(out, ciphertext...)
	return out, nil
}

func deriveContentKeys(ecdhSecret, authSecret, uaPubBytes, asPubBytes, salt []byte) (cek, nonce []byte) {
	prkKey := hkdfExtract(authSecret, ecdhSecret)
	keyInfo := make([]byte, 0, len("WebPush: info\x00")+len(uaPubBytes)+len(asPubBytes))
	keyInfo = append(keyInfo, "WebPush: info\x00"...)
	keyInfo = append(keyInfo, uaPubBytes...)
	keyInfo = append(keyInfo, asPubBytes...)
	ikm := hkdfExpand(prkKey, keyInfo, 32)

	prk := hkdfExtract(salt, ikm)
	cek = hkdfExpand(prk, []byte("Content-Encoding: aes128gcm\x00"), 16)
	nonce = hkdfExpand(prk, []byte("Content-Encoding: nonce\x00"), 12)
	return cek, nonce
}

func hkdfExtract(salt, ikm []byte) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write(ikm)
	return mac.Sum(nil)
}

func hkdfExpand(prk, info []byte, length int) []byte {
	mac := hmac.New(sha256.New, prk)
	mac.Write(info)
	mac.Write([]byte{0x01})
	out := mac.Sum(nil)
	return out[:length]
}

func (s *Sender) signVAPIDJWT(audience string, exp time.Time) (string, error) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{
		"aud": audience,
		"exp": exp.Unix(),
		"sub": s.subject,
	})
	if err != nil {
		return "", err
	}
	signingInput := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, sv, err := ecdsa.Sign(rand.Reader, s.vapidPrivate, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func decodeBase64URL(raw string) ([]byte, error) {
	clean := strings.TrimRight(strings.TrimSpace(raw), "=")
	return base64.RawURLEncoding.DecodeString(clean)
}

func isPublicIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || addr.IsInterfaceLocalMulticast() {
		return false
	}
	if addr.Is4() && cgnatPrefix.Contains(addr) {
		return false
	}
	return true
}

func newSafeHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, ErrInvalidEndpoint
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, ErrInvalidEndpoint
			}
			var chosen netip.Addr
			for _, ip := range ips {
				if isPublicIP(ip) {
					chosen = ip
					break
				}
			}
			if !chosen.IsValid() {
				return nil, ErrInvalidEndpoint
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(chosen.String(), port))
		},
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   requestTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
