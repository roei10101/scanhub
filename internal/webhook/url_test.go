package webhook

import (
	"net/netip"
	"strings"
	"testing"
)

func TestValidateURL(t *testing.T) {
	cases := []struct {
		url          string
		allowPrivate bool
		ok           bool
	}{
		{"https://hooks.example.com/scanhub", false, true},
		{"https://hooks.example.com:8443/a?b=c", false, true},
		{"https://93.184.215.14/hook", false, true},
		{"http://hooks.example.com/scanhub", false, false},
		{"ftp://hooks.example.com/", false, false},
		{"/relative/path", false, false},
		{"https://", false, false},
		{"https://user:pass@hooks.example.com/", false, false},
		{"https://hooks.example.com/#frag", false, false},
		{"https://localhost/hook", false, false},
		{"https://LOCALHOST./hook", false, false},
		{"https://api.localhost/hook", false, false},
		{"https://127.0.0.1/hook", false, false},
		{"https://10.0.0.8/hook", false, false},
		{"https://169.254.169.254/latest/meta-data", false, false},
		{"https://[::1]/hook", false, false},
		{"https://[fd00::1]/hook", false, false},
		{"https://" + strings.Repeat("a", MaxURLLength) + ".com/", false, false},
		{"http://localhost:9000/hook", true, true},
		{"http://10.0.0.8/hook", true, true},
		{"ftp://localhost/", true, false},
	}
	for _, tc := range cases {
		err := ValidateURL(tc.url, tc.allowPrivate)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateURL(%q, %v) = %v, want ok=%v", tc.url, tc.allowPrivate, err, tc.ok)
		}
	}
}

func TestIsPublic(t *testing.T) {
	cases := map[string]bool{
		"93.184.215.14":        true,
		"2606:4700::1111":      true,
		"0.0.0.0":              false,
		"127.0.0.1":            false,
		"10.1.2.3":             false,
		"172.16.0.1":           false,
		"192.168.1.1":          false,
		"169.254.169.254":      false,
		"100.100.100.200":      false, // carrier NAT / Alibaba metadata
		"198.18.0.1":           false,
		"224.0.0.1":            false,
		"255.255.255.255":      false,
		"::":                   false,
		"::1":                  false,
		"fe80::1":              false,
		"fd00:ec2::254":        false, // AWS IMDS over IPv6
		"::ffff:127.0.0.1":     false,
		"64:ff9b::a00:1":       false, // NAT64 for 10.0.0.1
		"::ffff:93.184.215.14": true,
	}
	for s, want := range cases {
		if got := IsPublic(netip.MustParseAddr(s)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", s, got, want)
		}
	}
}
