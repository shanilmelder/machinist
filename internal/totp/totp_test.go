package totp

import (
	"encoding/base32"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// rfcSecret is RFC 6238's SHA-1 test key, "12345678901234567890", in base32.
var rfcSecret = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))

func TestCodesMatchRFC6238(t *testing.T) {
	// RFC 6238 appendix B gives eight digits; an app shows the last six.
	for unix, want := range map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	} {
		got, err := Code(rfcSecret, Step(time.Unix(unix, 0)))
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("at %d: code = %s, want %s", unix, got, want)
		}
	}
}

func TestVerifyAcceptsNeighbouringPeriodsOnce(t *testing.T) {
	now := time.Unix(1234567890, 0)
	previous, _ := Code(rfcSecret, Step(now)-1)
	step, err := Verify(rfcSecret, previous[:3]+" "+previous[3:], now, 0)
	if err != nil {
		t.Fatalf("the last period's code was refused: %v", err)
	}
	if step != Step(now)-1 {
		t.Fatalf("step = %d, want %d", step, Step(now)-1)
	}
	if _, err := Verify(rfcSecret, previous, now, step); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a code used once worked again: %v", err)
	}
	stale, _ := Code(rfcSecret, Step(now)-2)
	if _, err := Verify(rfcSecret, stale, now, 0); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a code from a minute ago worked: %v", err)
	}
	if _, err := Verify(rfcSecret, "12345", now, 0); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a short code worked: %v", err)
	}
}

func TestNewSecretsWorkWithVerify(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 32 {
		t.Fatalf("secret %q is %d characters, want 32", secret, len(secret))
	}
	now := time.Now()
	code, _ := Code(secret, Step(now))
	if _, err := Verify(strings.ToLower(secret), code, now, 0); err != nil {
		t.Fatalf("a new secret's own code was refused: %v", err)
	}
}

func TestURIIsWhatAuthenticatorAppsRead(t *testing.T) {
	uri := URI("Machinist", "ada@example.com", "ABCDEF")
	parsed, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "otpauth" || parsed.Host != "totp" {
		t.Fatalf("uri = %s", uri)
	}
	if label, _ := url.PathUnescape(strings.TrimPrefix(parsed.EscapedPath(), "/")); label != "Machinist:ada@example.com" {
		t.Fatalf("label = %q", label)
	}
	query := parsed.Query()
	if query.Get("secret") != "ABCDEF" || query.Get("issuer") != "Machinist" || query.Get("digits") != "6" || query.Get("period") != "30" {
		t.Fatalf("query = %v", query)
	}
}

func TestLooksLikeCode(t *testing.T) {
	for text, want := range map[string]bool{"123456": true, "123 456": true, "12345": false, "abcd-efgh-ijkl": false, "12345a": false} {
		if got := LooksLikeCode(text); got != want {
			t.Errorf("LooksLikeCode(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestQRSVGDrawsACode(t *testing.T) {
	svg, err := QRSVG(URI("Machinist", "ada@example.com", rfcSecret))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(svg, "<svg ") || !strings.Contains(svg, `fill="#fff"`) || !strings.Contains(svg, "<path fill=\"#000\" d=\"M") {
		t.Fatalf("svg = %.200s", svg)
	}
}
