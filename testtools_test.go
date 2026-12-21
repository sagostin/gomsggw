package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func fakeProvider(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	oldT, oldW, oldO := telnyxAPIBase, twilioAPIBase, onevoiceplusAPIBase
	telnyxAPIBase, twilioAPIBase, onevoiceplusAPIBase = srv.URL, srv.URL, srv.URL
	t.Cleanup(func() { telnyxAPIBase, twilioAPIBase, onevoiceplusAPIBase = oldT, oldW, oldO })
}

func TestCheckCarrierCredentials(t *testing.T) {
	fakeProvider(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/balance":
			if r.Header.Get("Authorization") != "Bearer good" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"data":{"balance":"1.00"}}`))
		case r.URL.Path == "/messaging_profiles/p1":
			w.Write([]byte(`{"data":{"name":"Main"}}`))
		case r.URL.Path == "/messaging_profiles/missing":
			w.WriteHeader(404)
		case r.URL.Path == "/Accounts/AC1.json":
			u, p, _ := r.BasicAuth()
			if u != "AC1" || p != "tok" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"status":"suspended","friendly_name":"Acme"}`))
		case r.URL.Path == "/sms/outbound":
			if r.Header.Get("X-TELUS-SDF-Developer-Key") != "dev" {
				w.WriteHeader(403)
				return
			}
			w.WriteHeader(400)
		default:
			w.WriteHeader(500)
		}
	})

	cases := []struct {
		name   string
		c      Carrier
		secret string
		ok     bool
		has    string
	}{
		{"telnyx good", Carrier{Type: "telnyx"}, "good", true, "accepted the API key"},
		{"telnyx bad", Carrier{Type: "telnyx"}, "bad", false, "rejected"},
		{"telnyx profile", Carrier{Type: "telnyx", ProfileID: "p1"}, "good", true, "“Main”"},
		{"telnyx missing profile", Carrier{Type: "telnyx", ProfileID: "missing"}, "good", false, "doesn't exist"},
		{"twilio suspended", Carrier{Type: "twilio", Username: "AC1"}, "tok", false, "suspended"},
		{"twilio bad", Carrier{Type: "twilio", Username: "AC1"}, "nope", false, "rejected"},
		{"ovp good", Carrier{Type: "onevoiceplus"}, "dev", true, "accepted"},
		{"ovp bad", Carrier{Type: "onevoiceplus"}, "x", false, "rejected"},
	}
	for _, tc := range cases {
		ok, detail := checkCarrierCredentials(tc.c, tc.secret)
		assert.Equal(t, tc.ok, ok, tc.name+": "+detail)
		assert.Contains(t, detail, tc.has, tc.name)
	}
}

func TestCheckCarrierCredentialsUnreachable(t *testing.T) {
	old := telnyxAPIBase
	telnyxAPIBase = "http://127.0.0.1:1"
	defer func() { telnyxAPIBase = old }()
	oldC := testToolHTTPClient
	testToolHTTPClient = &http.Client{Timeout: 2 * time.Second}
	defer func() { testToolHTTPClient = oldC }()
	ok, detail := checkCarrierCredentials(Carrier{Type: "telnyx"}, "k")
	assert.False(t, ok)
	assert.Contains(t, detail, "Couldn't reach")
}
