package mijnhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider/test"
)

var ctx = context.Background()

const zone = "example.com."

func equal(t *testing.T, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func txt(name, value string) []libdns.Record {
	return []libdns.Record{libdns.RR{Name: name, Type: "TXT", Data: value}}
}

func TestSuiteAgainstFake(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusConflict} {
		t.Run(fmt.Sprintf("duplicate status %d", status), func(t *testing.T) {
			fake, provider := newFake(t, baseRecords...)
			fake.existsStatus = status
			before := fake.dump()
			test.RunProviderTests(t, provider(), test.TestAll)
			// The suite leaves its set records test behind.
			after := slices.DeleteFunc(fake.dump(), func(s string) bool { return strings.Contains(s, "libdns.test") })
			equal(t, after, before)
		})
	}
}

func TestCertificateRequest(t *testing.T) {
	records := append(slices.Clone(baseRecords),
		client.DNSRecord{Type: "ALIAS", Name: "alias.example.com.", Value: "other.example.net.", TTL: 3600},
		client.DNSRecord{Type: "CAA", Name: "odd.example.com.", Value: "not a caa value", TTL: 3600},
	)
	fake, provider := newFake(t, records...)
	before := fake.dump()
	p := provider()

	// Caddy asks for exactly one record back and deletes that one afterwards.
	added, err := p.AppendRecords(ctx, zone, txt("_acme-challenge.subdomain", "token"))

	if err != nil || len(added) != 1 {
		t.Fatal(added, err)
	}

	removed, err := p.DeleteRecords(ctx, zone, added)

	if err != nil || len(removed) != 1 {
		t.Fatal(removed, err)
	}

	equal(t, fake.dump(), before)
	equal(t, fake.writes(), []string{"POST", "DELETE"})
}

func TestTwoValuesOnOneName(t *testing.T) {
	fake, provider := newFake(t)
	p := provider()

	first, err := p.AppendRecords(ctx, zone, txt("_acme-challenge", "apex"))

	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.AppendRecords(ctx, zone, txt("_acme-challenge", "wildcard")); err != nil {
		t.Fatal(err)
	}

	if _, err := p.DeleteRecords(ctx, zone, first); err != nil {
		t.Fatal(err)
	}

	equal(t, fake.dump(), []string{"_acme-challenge.example.com. 3600 TXT wildcard"})
}

func TestExistingValue(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusConflict} {
		fake, provider := newFake(t)
		fake.existsStatus = status
		p := provider()

		for _, name := range []string{"_acme-challenge.www", "other"} {
			if _, err := p.AppendRecords(ctx, zone, txt(name, "value")); err != nil {
				t.Fatal(err)
			}
		}

		added, err := p.AppendRecords(ctx, zone, txt("_acme-challenge.www", "value"))

		if err != nil || len(added) != 1 {
			t.Fatalf("leftover challenge with status %d: %v %v", status, added, err)
		}

		added, err = p.AppendRecords(ctx, zone, txt("other", "value"))

		if !errors.Is(err, client.ErrRecordExists) || len(added) != 0 {
			t.Fatalf("duplicate with status %d: %v %v", status, added, err)
		}
	}
}

func TestConcurrentProviders(t *testing.T) {
	fake, provider := newFake(t)

	var wg sync.WaitGroup

	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := provider().AppendRecords(ctx, zone, txt(fmt.Sprintf("n%d", i), "v")); err != nil {
				t.Error(err)
			}
		}()
	}

	wg.Wait()

	if n := len(fake.dump()); n != 20 {
		t.Fatalf("expected 20 records, got %d", n)
	}
}

func TestSetRecords(t *testing.T) {
	fake, provider := newFake(t, baseRecords...)
	before := fake.dump()
	p := provider()

	address := func(ip string) libdns.Record {
		return libdns.Address{Name: "@", IP: netip.MustParseAddr(ip), TTL: time.Hour}
	}

	// Setting what is there changes nothing.
	changed, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.1"), address("192.0.2.2"), address("192.0.2.1")})

	if err != nil || len(changed) != 0 {
		t.Fatal(changed, err)
	}

	equal(t, fake.writes(), nil)
	equal(t, fake.dump(), before)

	// A new value for a CNAME is one change, without a moment without record.
	if _, err := p.SetRecords(ctx, zone, []libdns.Record{libdns.CNAME{Name: "www", Target: "new.example.com."}}); err != nil {
		t.Fatal(err)
	}

	equal(t, fake.writes(), []string{"PATCH"})

	// Three values from two, then one from three.
	if _, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.1"), address("192.0.2.3"), address("192.0.2.4")}); err != nil {
		t.Fatal(err)
	}

	equal(t, fake.writes(), []string{"PATCH", "POST"})

	if _, err := p.SetRecords(ctx, zone, []libdns.Record{address("192.0.2.9")}); err != nil {
		t.Fatal(err)
	}

	equal(t, fake.writes(), []string{"PATCH", "DELETE", "DELETE"})

	// A different TTL for the same value.
	if _, err := p.SetRecords(ctx, zone, []libdns.Record{libdns.Address{Name: "@", IP: netip.MustParseAddr("192.0.2.9"), TTL: time.Minute}}); err != nil {
		t.Fatal(err)
	}

	equal(t, fake.writes(), []string{"PATCH"})

	got := slices.DeleteFunc(fake.dump(), func(s string) bool { return !strings.HasPrefix(s, "example.com. ") || !strings.Contains(s, " A ") })
	equal(t, got, []string{"example.com. 60 A 192.0.2.9"})
}

func TestSetHTTPSRecord(t *testing.T) {
	fake, provider := newFake(t)
	p := provider()

	// What Caddy publishes for Encrypted Client Hello.
	record := libdns.ServiceBinding{
		Scheme: "https", Name: "@", TTL: 5 * time.Minute, Priority: 2, Target: ".",
		Params: libdns.SvcParams{"ech": {"AJT+DQBG5w=="}, "alpn": {"h3", "h2", "http/1.1"}},
	}

	// libdns writes the parameters in random order, so try more than once.
	for range 30 {
		if _, err := p.SetRecords(ctx, zone, []libdns.Record{record}); err != nil {
			t.Fatal(err)
		}
	}

	equal(t, fake.writes(), []string{"POST"})
	equal(t, fake.dump(), []string{`example.com. 300 HTTPS 2 . alpn=h3,h2,http/1.1 ech="AJT+DQBG5w=="`})

	removed, err := p.DeleteRecords(ctx, zone, []libdns.Record{record})

	if err != nil || len(removed) != 1 {
		t.Fatal(removed, err)
	}
}

func TestDeleteNothing(t *testing.T) {
	fake, provider := newFake(t, baseRecords...)

	removed, err := provider().DeleteRecords(ctx, zone, txt("absent", "value"))

	if err != nil || len(removed) != 0 {
		t.Fatal(removed, err)
	}

	equal(t, fake.writes(), nil)
}

func TestDebugLogHasNoKey(t *testing.T) {
	_, provider := newFake(t)

	for level := 1; level <= 3; level++ {
		var log bytes.Buffer

		p := provider()
		p.SetDebug(clientutils.OutputLevel(level), &log)

		if _, err := p.AppendRecords(ctx, zone, txt(fmt.Sprintf("level%d", level), "v")); err != nil {
			t.Fatal(err)
		}

		if log.Len() == 0 || strings.Contains(log.String(), testKey) {
			t.Fatalf("level %d: %q", level, log.String())
		}
	}
}

func TestRateLimit(t *testing.T) {
	fake, provider := newFake(t)
	fake.limited = 2

	if _, err := provider().AppendRecords(ctx, zone, txt("a", "v")); err != nil {
		t.Fatal(err)
	}

	equal(t, fake.writes(), []string{"POST", "POST", "POST"})

	fake.limited = 100

	if _, err := provider().AppendRecords(ctx, zone, txt("b", "v")); err == nil {
		t.Fatal("expected an error")
	}

	if n := len(fake.writes()); n != 4 {
		t.Fatalf("expected 4 attempts, got %d", n)
	}
}

func TestRefusedKey(t *testing.T) {
	_, provider := newFake(t)
	p := provider()
	p.ApiKey = "wrong"

	_, err := p.AppendRecords(ctx, zone, txt("a", "v"))

	if err == nil || !strings.Contains(err.Error(), "No valid API key set") {
		t.Fatal(err)
	}
}

func TestRedirectDoesNotTakeTheKey(t *testing.T) {
	var reached bool

	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer target.Close()

	source := httptest.NewServer(http.RedirectHandler(target.URL, http.StatusTemporaryRedirect))
	defer source.Close()

	base, _ := url.Parse(source.URL + "/api/v2/")
	p := &Provider{ApiKey: testKey, BaseUri: (*ApiBaseUri)(base)}

	if _, err := p.GetRecords(ctx, zone); err == nil || reached {
		t.Fatal("redirect followed", err)
	}
}
