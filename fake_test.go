package mijnhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/libdns/mijnhost/client"
)

// fakeAPI follows the documented behaviour of the mijn.host DNS endpoints, see
// https://mijn.host/api/v2/openapi.json. It is not the real API.
type fakeAPI struct {
	t *testing.T

	mutex   sync.Mutex
	records []client.DNSRecord
	calls   []string

	// existsStatus is the status for adding a value that is there already. The
	// documentation does not say which it is.
	existsStatus int
	// limited is the number of requests to refuse with 429 first.
	limited int
}

const testKey = "mh_pat_secret"

var baseRecords = []client.DNSRecord{
	{Type: "A", Name: "example.com.", Value: "192.0.2.1", TTL: 3600},
	{Type: "A", Name: "example.com.", Value: "192.0.2.2", TTL: 3600},
	{Type: "AAAA", Name: "example.com.", Value: "2001:db8::1", TTL: 3600},
	{Type: "MX", Name: "example.com.", Value: "10 mail.example.com.", TTL: 3600},
	{Type: "TXT", Name: "example.com.", Value: "v=spf1 -all", TTL: 3600},
	{Type: "CAA", Name: "example.com.", Value: `0 issue "letsencrypt.org"`, TTL: 3600},
	{Type: "A", Name: "*.subdomain.example.com.", Value: "10.0.0.1", TTL: 900},
	{Type: "CNAME", Name: "www.example.com.", Value: "example.com.", TTL: 3600},
	{Type: "SRV", Name: "_sip._tcp.example.com.", Value: "10 5 5060 sip.example.com.", TTL: 3600},
	{Type: "TXT", Name: "long.example.com.", Value: "ttl-two-days", TTL: 172800},
}

func newFake(t *testing.T, records ...client.DNSRecord) (*fakeAPI, func() *Provider) {
	fake := &fakeAPI{t: t, records: slices.Clone(records), existsStatus: http.StatusConflict}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	base, err := url.Parse(server.URL + "/api/v2/")

	if err != nil {
		t.Fatal(err)
	}

	return fake, func() *Provider {
		return &Provider{ApiKey: testKey, BaseUri: (*ApiBaseUri)(base)}
	}
}

func reply(w http.ResponseWriter, code int, description string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"status": code, "status_description": description, "data": data})
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	f.calls = append(f.calls, r.Method)

	if r.Header.Get("Api-Key") != testKey {
		reply(w, 401, "No valid API key set", nil)
		return
	}

	if f.limited > 0 {
		f.limited--
		w.Header().Set("Retry-After", "0")
		reply(w, 429, "Too many requests", nil)
		return
	}

	if r.URL.Path == "/api/v2/domains" {
		reply(w, 200, "Request successful", map[string]any{"domains": []client.Domain{{Domain: "example.com"}}})
		return
	}

	if r.URL.Path != "/api/v2/domains/example.com/dns" {
		reply(w, 404, "Unknown endpoint", nil)
		return
	}

	if r.Method == http.MethodGet {
		reply(w, 200, "Request successful", map[string]any{"domain": "example.com", "records": f.records})
		return
	}

	if r.Method == http.MethodPut {
		f.t.Error("the provider replaced the whole zone")
		reply(w, 400, "not allowed in this test", nil)
		return
	}

	var body struct{ Record client.DNSRecord }

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		reply(w, 400, err.Error(), nil)
		return
	}

	record := body.Record

	if record.Type == "" || record.Name == "" || record.Value == "" || !strings.HasSuffix(record.Name, ".") {
		reply(w, 400, "No record provided", nil)
		return
	}

	inSet := func(other client.DNSRecord) bool {
		return other.Type == record.Type && sameName(other.Name, record.Name)
	}
	find := func(value string) int {
		return slices.IndexFunc(f.records, func(other client.DNSRecord) bool { return inSet(other) && other.Value == value })
	}
	first := slices.IndexFunc(f.records, inSet)

	switch r.Method {
	case http.MethodPost, http.MethodPatch:
		old := record.OldValue
		record.OldValue = ""

		if record.TTL == 0 {
			record.TTL = 3600
			if first >= 0 {
				record.TTL = f.records[first].TTL
			}
		}

		if r.Method == http.MethodPost {
			if find(record.Value) >= 0 {
				reply(w, f.existsStatus, "DNS record already exists", nil)
				return
			}
			if record.Type == "CNAME" && first >= 0 {
				reply(w, 400, "A CNAME can have only one value", nil)
				return
			}
			f.records = append(f.records, record)
			reply(w, 200, "DNS record successfully added", nil)
			return
		}

		index := first

		if old != "" && first >= 0 {
			if index = find(old); index < 0 {
				reply(w, 404, "Record not found", nil)
				return
			}
		}

		if index < 0 {
			f.records = append(f.records, record)
		} else {
			f.records[index] = record
		}

		reply(w, 200, "DNS successfully updated", nil)
	case http.MethodDelete:
		index := find(record.Value)

		if index < 0 {
			reply(w, 404, "Record not found", nil)
			return
		}

		f.records = slices.Delete(f.records, index, index+1)
		reply(w, 200, "DNS record successfully deleted", nil)
	default:
		reply(w, 405, "Wrong request method", nil)
	}
}

func (f *fakeAPI) dump() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	var ret []string

	for _, r := range f.records {
		ret = append(ret, fmt.Sprintf("%s %d %s %s", strings.ToLower(r.Name), r.TTL, r.Type, r.Value))
	}

	sort.Strings(ret)

	return ret
}

// writes returns the calls that changed something since the last call.
func (f *fakeAPI) writes() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()

	var ret []string

	for _, call := range f.calls {
		if call != http.MethodGet {
			ret = append(ret, call)
		}
	}

	f.calls = nil

	return ret
}
