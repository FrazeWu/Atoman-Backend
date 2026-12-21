package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func generateTestVAPID(t *testing.T) Config {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate vapid key: %v", err)
	}
	return Config{
		PublicKey:  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		PrivateKey: base64.RawURLEncoding.EncodeToString(priv.Bytes()),
		Subject:    "mailto:test@atoman.org",
	}
}

func decryptPayloadForTest(t *testing.T, body []byte, uaPriv *ecdh.PrivateKey, authSecret []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("ciphertext header too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != defaultRecordSize {
		t.Fatalf("unexpected record size: %d", rs)
	}
	idLen := int(body[20])
	if idLen != 65 || len(body) < 21+idLen {
		t.Fatalf("unexpected key id len: %d", idLen)
	}
	asPubBytes := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]
	asPub, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		t.Fatalf("parse as pub: %v", err)
	}
	ecdhSecret, err := uaPriv.ECDH(asPub)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	cek, nonce := deriveContentKeys(ecdhSecret, authSecret, uaPriv.PublicKey().Bytes(), asPubBytes, salt)
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing final record delimiter 0x02: %v", plain)
	}
	return plain[:len(plain)-1]
}

func TestEncryptAndSendRoundTrip(t *testing.T) {
	cfg := generateTestVAPID(t)
	sender, err := NewSender(cfg)
	if err != nil {
		t.Fatalf("new sender: %v", err)
	}

	uaPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ua key: %v", err)
	}
	authSecret := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, authSecret); err != nil {
		t.Fatalf("auth secret: %v", err)
	}

	var gotBody []byte
	var gotAuth, gotEncoding string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotEncoding = r.Header.Get("Content-Encoding")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	sender.httpClient = srv.Client()
	sender.allowTestURL = true

	sub := Subscription{
		Endpoint: srv.URL + "/push/sub1",
		P256DH:   base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(authSecret),
	}
	msg := Message{Title: "新回复", Body: "有人回复了你的评论", URL: "/inbox"}
	status, err := sender.Send(context.Background(), sub, msg)
	if err != nil || status != http.StatusCreated {
		t.Fatalf("send failed: status=%d err=%v", status, err)
	}
	if gotEncoding != "aes128gcm" {
		t.Fatalf("expected aes128gcm, got %q", gotEncoding)
	}
	if !strings.HasPrefix(gotAuth, "vapid t=") || !strings.Contains(gotAuth, ", k="+cfg.PublicKey) {
		t.Fatalf("unexpected vapid auth header: %q", gotAuth)
	}
	// Verify ES256 signature on JWT.
	tokenPart := strings.TrimPrefix(strings.Split(gotAuth, ",")[0], "vapid t=")
	parts := strings.Split(tokenPart, ".")
	if len(parts) != 3 {
		t.Fatalf("invalid jwt format")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		t.Fatalf("invalid jwt signature len=%d err=%v", len(sig), err)
	}
	pubRaw, _ := base64.RawURLEncoding.DecodeString(cfg.PublicKey)
	pub := &ecdsa.PublicKey{
		Curve: elliptic.P256(),
		X:     new(big.Int).SetBytes(pubRaw[1:33]),
		Y:     new(big.Int).SetBytes(pubRaw[33:65]),
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatalf("jwt es256 signature did not verify")
	}

	plain := decryptPayloadForTest(t, gotBody, uaPriv, authSecret)
	var decoded Message
	if err := json.Unmarshal(plain, &decoded); err != nil {
		t.Fatalf("decode decrypted msg: %v", err)
	}
	if decoded != msg {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", decoded, msg)
	}
}

func TestValidateEndpointBlocksSSRF(t *testing.T) {
	bad := []string{
		"",
		"http://fcm.googleapis.com/fcm/send/abc",
		"https://localhost/push",
		"https://127.0.0.1/push",
		"https://10.0.0.1/push",
		"https://192.168.1.1/push",
		"https://169.254.169.254/latest/meta-data",
		"https://100.64.0.1/push",
		"https://user:pass@fcm.googleapis.com/push",
		"https://fcm.googleapis.com:8443/push",
	}
	for _, raw := range bad {
		if _, err := ValidateEndpoint(raw); !errors.Is(err, ErrInvalidEndpoint) {
			t.Fatalf("expected ErrInvalidEndpoint for %q, got %v", raw, err)
		}
	}
	if _, err := ValidateEndpoint("https://fcm.googleapis.com/fcm/send/abc"); err != nil {
		t.Fatalf("expected valid endpoint, got %v", err)
	}
}

func TestSendReportsExpiredOn410(t *testing.T) {
	cfg := generateTestVAPID(t)
	sender, _ := NewSender(cfg)
	uaPriv, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := bytes.Repeat([]byte{0x07}, 16)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer srv.Close()
	sender.httpClient = srv.Client()
	sender.allowTestURL = true
	_, err := sender.Send(context.Background(), Subscription{
		Endpoint: srv.URL + "/gone",
		P256DH:   base64.RawURLEncoding.EncodeToString(uaPriv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(auth),
	}, Message{Title: "t", Body: "b", URL: "/"})
	if !errors.Is(err, ErrSubscriptionExpired) {
		t.Fatalf("expected ErrSubscriptionExpired, got %v", err)
	}
}
