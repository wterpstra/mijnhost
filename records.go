package mijnhost

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
)

func toRR(record client.DNSRecord, zone string) libdns.RR {
	return libdns.RR{
		Name: libdns.RelativeName(record.Name, zone),
		Type: record.Type,
		TTL:  time.Duration(record.TTL) * time.Second,
		Data: record.Value,
	}
}

func toAPI(rr libdns.RR, zone string) client.DNSRecord {

	var record = client.DNSRecord{
		Type:  rr.Type,
		Name:  fqdn(libdns.AbsoluteName(rr.Name, zone)),
		Value: rr.Data,
		TTL:   int(rr.TTL / time.Second),
	}

	if isServiceBinding(rr.Type) {
		record.Value = canonical(rr.Type, rr.Data)
	}

	return record
}

// typed returns the record as its specific libdns type. A record that libdns
// cannot parse is returned as it is, so that one odd record does not make the
// whole zone unreadable.
func typed(rr libdns.RR) libdns.Record {

	if record, err := rr.Parse(); err == nil {
		return record
	}

	return rr
}

// parseAll checks all input records before anything is written.
func parseAll(records []libdns.Record) ([]libdns.Record, error) {

	var ret = make([]libdns.Record, len(records))

	for i, record := range records {
		parsed, err := record.RR().Parse()

		if err != nil {
			return nil, err
		}

		ret[i] = parsed
	}

	return ret, nil
}

// setKey identifies a record set.
type setKey struct{ name, rtype string }

func keyOf(rr libdns.RR, zone string) setKey {
	return setKey{
		name:  strings.ToLower(fqdn(libdns.AbsoluteName(rr.Name, zone))),
		rtype: strings.ToUpper(rr.Type),
	}
}

func matchesAny(existing libdns.RR, inputs []libdns.Record, zone string) bool {

	var key = keyOf(existing, zone)

	return slices.ContainsFunc(inputs, func(input libdns.Record) bool {
		rr := input.RR()
		want := keyOf(rr, zone)

		return want.name == key.name &&
			(want.rtype == "" || want.rtype == key.rtype) &&
			(rr.Data == "" || canonical(existing.Type, rr.Data) == canonical(existing.Type, existing.Data)) &&
			(rr.TTL == 0 || rr.TTL == existing.TTL)
	})
}

func isAcmeChallenge(rr libdns.RR) bool {
	label, _, _ := strings.Cut(rr.Name, ".")

	return strings.EqualFold(rr.Type, "TXT") && strings.EqualFold(label, "_acme-challenge")
}

func isServiceBinding(rtype string) bool {
	return rtype == "HTTPS" || rtype == "SVCB"
}

// canonical returns a value in one fixed spelling, to compare values with.
func canonical(rtype, data string) string {

	if isServiceBinding(rtype) {
		if value, ok := formatServiceBinding(data); ok {
			return value
		}

		return data
	}

	if record, err := (libdns.RR{Name: "@", Type: rtype, Data: data}).Parse(); err == nil {
		return record.RR().Data
	}

	return data
}

// svcParamKeys are the registered SvcParamKey numbers of RFC 9460.
var svcParamKeys = map[string]int{
	"mandatory":       0,
	"alpn":            1,
	"no-default-alpn": 2,
	"port":            3,
	"ipv4hint":        4,
	"ech":             5,
	"ipv6hint":        6,
}

func svcParamNumber(key string) int {

	if number, ok := svcParamKeys[key]; ok {
		return number
	}

	if number, err := strconv.Atoi(strings.TrimPrefix(key, "key")); err == nil {
		return number
	}

	return 1 << 16
}

// formatServiceBinding writes the value of an HTTPS or SVCB record with the
// parameters in key order and the ech value quoted. mijn.host refuses other
// spellings (see libdns/mijnhost issue 8) and libdns writes the parameters in
// random order.
func formatServiceBinding(data string) (string, bool) {

	priority, rest, ok := strings.Cut(strings.TrimSpace(data), " ")

	if !ok {
		return "", false
	}

	target, rest, _ := strings.Cut(strings.TrimSpace(rest), " ")
	params, err := libdns.ParseSvcParams(rest)

	if err != nil {
		return "", false
	}

	var keys = make([]string, 0, len(params))

	for key := range params {
		keys = append(keys, key)
	}

	slices.SortFunc(keys, func(a, b string) int {
		if x := svcParamNumber(a) - svcParamNumber(b); x != 0 {
			return x
		}
		return strings.Compare(a, b)
	})

	var parts = []string{priority, target}

	for _, key := range keys {
		var values = make([]string, len(params[key]))

		for i, value := range params[key] {
			values[i] = strings.NewReplacer(`"`, `\"`, `,`, `\,`).Replace(value)
		}

		value := strings.Join(values, ",")

		if value == "" {
			parts = append(parts, key)
			continue
		}

		if key == "ech" || strings.ContainsAny(value, `" `) {
			value = `"` + value + `"`
		}

		parts = append(parts, key+"="+value)
	}

	return strings.Join(parts, " "), true
}
