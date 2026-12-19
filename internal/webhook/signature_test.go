package webhook

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSignVerifyRoundTrip(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	body := []byte(`{"type":"scan.finished"}`)
	now := time.Unix(1_800_000_000, 0)
	header := Sign(secret, now, body)
	if !strings.HasPrefix(header, "t=1800000000,v1=") {
		t.Fatalf("header = %q", header)
	}
	if err := Verify(secret, header, body, now.Add(time.Minute), 5*time.Minute); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestVerifyRejects(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	body := []byte(`{"a":1}`)
	now := time.Unix(1_800_000_000, 0)
	good := Sign(secret, now, body)
	cases := map[string]struct {
		secret []byte
		header string
		body   string
		at     time.Time
	}{
		"other body":       {secret, good, `{"a":2}`, now},
		"other secret":     {[]byte("another secret, also long enough!"), good, string(body), now},
		"too old":          {secret, good, string(body), now.Add(6 * time.Minute)},
		"from the future":  {secret, good, string(body), now.Add(-6 * time.Minute)},
		"empty":            {secret, "", string(body), now},
		"no signature":     {secret, "t=1800000000", string(body), now},
		"no timestamp":     {secret, "v1=" + strings.SplitN(good, ",v1=", 2)[1], string(body), now},
		"timestamp edited": {secret, strings.Replace(good, "t=1800000000", "t=1800000001", 1), string(body), now},
		"not hex":          {secret, "t=1800000000,v1=zz", string(body), now},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := Verify(tc.secret, tc.header, []byte(tc.body), tc.at, 5*time.Minute)
			if !errors.Is(err, ErrBadSignature) {
				t.Fatalf("Verify = %v, want ErrBadSignature", err)
			}
		})
	}
}

func TestVerifyAcceptsAnyMatchingV1(t *testing.T) {
	// During a secret rotation a sender may attach two signatures.
	oldSecret, newSecret := []byte("old secret, at least 32 bytes long"), []byte("new secret, at least 32 bytes long")
	body := []byte(`{}`)
	now := time.Now()
	header := Sign(newSecret, now, body, oldSecret)
	if n := strings.Count(header, ",v1="); n != 2 {
		t.Fatalf("header %q has %d signatures, want 2", header, n)
	}
	for _, secret := range [][]byte{oldSecret, newSecret} {
		if err := Verify(secret, header, body, now, time.Minute); err != nil {
			t.Fatalf("Verify: %v", err)
		}
	}
	if err := Verify([]byte("unrelated secret, 32 bytes or more"), header, body, now, time.Minute); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("Verify with an unrelated secret = %v, want ErrBadSignature", err)
	}
}
