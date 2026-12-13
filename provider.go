// Package mijnhost implements the libdns interfaces for the mijn.host API.
//
// Records are changed one at a time (POST, PATCH and DELETE). The provider never
// replaces a whole zone, so records it was not asked to change are not touched.
// A call with several records is not atomic: when it fails, part of the changes
// may have been made.
package mijnhost

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/libdns/libdns"
	"github.com/libdns/mijnhost/client"
	"github.com/pbergman/http-client-utils"
)

// writeLock makes changes within one process wait for each other. It is shared
// by all providers, because a caller like Caddy creates more than one for the
// same zone. A channel, so that waiting can be cancelled.
var writeLock = make(chan struct{}, 1)

func lockWrites(ctx context.Context) (func(), error) {
	select {
	case writeLock <- struct{}{}:
		return func() { <-writeLock }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type Provider struct {
	// ApiKey used for authenticating the mijn.host api, either a personal access
	// token or an older API key, see:
	// https://mijn.host/api/doc/doc-343216
	ApiKey string `json:"api_key"`
	// BaseUri used for the api calls and will default to https://mijn.host/api/v2/
	BaseUri *ApiBaseUri `json:"base_uri"`

	// DebugLevel sets the verbosity for logging API requests and responses.
	DebugLevel clientutils.OutputLevel `json:"debug_level"`
	// DebugOut defines the output destination for debug logs.
	// Defaults to standard output (STDOUT).
	DebugOut io.Writer `json:"-"`

	// UserAgent identifies this client so it is easily distinguishable
	// among connected agents in the API panel.
	UserAgent string `json:"user_agent"`

	client *client.ApiClient
	once   sync.Once
}

func (p *Provider) init() {

	if nil == p.BaseUri {
		p.BaseUri = DefaultApiBaseUri()
	}

	if nil == p.DebugOut {
		p.DebugOut = os.Stdout
	}
}

func (p *Provider) getClient() *client.ApiClient {

	p.once.Do(func() {
		p.init()
		p.client = client.NewApiClient(p)
	})

	return p.client
}

// GetRecords returns all records of the zone.
func (p *Provider) GetRecords(ctx context.Context, zone string) ([]libdns.Record, error) {

	zone = fqdn(zone)
	records, err := p.getClient().GetRecords(ctx, zone)

	if err != nil {
		return nil, err
	}

	var ret = make([]libdns.Record, len(records))

	for i, record := range records {
		ret[i] = typed(toRR(record, zone))
	}

	return ret, nil
}

// AppendRecords adds the records to the zone and returns the ones it added.
//
// Adding a value that is already there is an error, except for a TXT record
// named _acme-challenge. An interrupted certificate request can leave one behind
// and the next attempt asks for the same value again.
func (p *Provider) AppendRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {

	zone = fqdn(zone)

	inputs, err := parseAll(records)

	if err != nil {
		return nil, err
	}

	unlock, err := lockWrites(ctx)

	if err != nil {
		return nil, err
	}

	defer unlock()

	var ret = make([]libdns.Record, 0, len(inputs))

	for _, input := range inputs {
		rr := input.RR()
		err := p.getClient().AddRecord(ctx, zone, toAPI(rr, zone))

		if errors.Is(err, client.ErrRecordExists) && isAcmeChallenge(rr) {
			err = nil
		}

		if err != nil {
			return ret, err
		}

		ret = append(ret, input)
	}

	return ret, nil
}

// SetRecords makes the input records the only values of their record sets and
// returns the records it added or changed. Other record sets are not touched.
//
// Values are replaced or added before surplus values are deleted, so a record
// set is never empty in between.
func (p *Provider) SetRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {

	zone = fqdn(zone)

	inputs, err := parseAll(records)

	if err != nil {
		return nil, err
	}

	unlock, err := lockWrites(ctx)

	if err != nil {
		return nil, err
	}

	defer unlock()

	existing, err := p.getClient().GetRecords(ctx, zone)

	if err != nil {
		return nil, err
	}

	// Group the input by record set, keeping the order of the input.
	var order []setKey
	var sets = make(map[setKey][]libdns.Record)

	for _, input := range inputs {
		rr := input.RR()
		key := keyOf(rr, zone)

		if _, ok := sets[key]; !ok {
			order = append(order, key)
		}

		sets[key] = append(sets[key], input)
	}

	var ret = make([]libdns.Record, 0)

	for _, key := range order {
		changed, err := p.setRecordSet(ctx, zone, key, sets[key], existing)
		ret = append(ret, changed...)

		if err != nil {
			return ret, err
		}
	}

	return ret, nil
}

func (p *Provider) setRecordSet(ctx context.Context, zone string, key setKey, wanted []libdns.Record, existing []client.DNSRecord) ([]libdns.Record, error) {

	var surplus = make([]client.DNSRecord, 0)
	var present = make(map[string]client.DNSRecord)

	for _, record := range existing {
		rr := toRR(record, zone)

		if keyOf(rr, zone) != key {
			continue
		}

		value := canonical(rr.Type, rr.Data)

		if _, ok := present[value]; ok {
			continue
		}

		present[value] = record
		surplus = append(surplus, record)
	}

	// Split the wanted records in the ones that are there and the missing ones.
	var seen = make(map[string]bool)
	var missing, retime []libdns.Record

	for _, input := range wanted {
		rr := input.RR()
		value := canonical(rr.Type, rr.Data)

		if seen[value] {
			continue
		}

		seen[value] = true

		record, ok := present[value]

		if !ok {
			missing = append(missing, input)
			continue
		}

		if ttl := toAPI(rr, zone).TTL; ttl != 0 && ttl != record.TTL {
			retime = append(retime, input)
		}
	}

	var keep = surplus[:0]

	for _, record := range surplus {
		rr := toRR(record, zone)

		if !seen[canonical(rr.Type, rr.Data)] {
			keep = append(keep, record)
		}
	}

	surplus = keep

	var ret = make([]libdns.Record, 0, len(missing)+len(retime))

	for _, input := range retime {
		rr := input.RR()
		record := toAPI(rr, zone)
		record.OldValue = present[canonical(rr.Type, rr.Data)].Value
		record.Value = record.OldValue

		if err := p.getClient().UpdateRecord(ctx, zone, record); err != nil {
			return ret, err
		}

		ret = append(ret, input)
	}

	for _, input := range missing {
		var record = toAPI(input.RR(), zone)
		var err error

		if len(surplus) > 0 {
			record.OldValue = surplus[0].Value
			surplus = surplus[1:]
			err = p.getClient().UpdateRecord(ctx, zone, record)
		} else {
			err = p.getClient().AddRecord(ctx, zone, record)
		}

		if err != nil {
			return ret, err
		}

		ret = append(ret, input)
	}

	for _, record := range surplus {
		err := p.getClient().DeleteRecord(ctx, zone, client.DNSRecord{Type: record.Type, Name: record.Name, Value: record.Value})

		if err != nil && !errors.Is(err, client.ErrRecordNotFound) {
			return ret, err
		}
	}

	return ret, nil
}

// DeleteRecords deletes the records that match the input and returns the ones it
// deleted. An empty type, value or TTL in the input matches any.
func (p *Provider) DeleteRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {

	zone = fqdn(zone)

	unlock, err := lockWrites(ctx)

	if err != nil {
		return nil, err
	}

	defer unlock()

	// Read first, to delete with the name and value as the API has them.
	existing, err := p.getClient().GetRecords(ctx, zone)

	if err != nil {
		return nil, err
	}

	var ret = make([]libdns.Record, 0)

	for _, record := range existing {
		rr := toRR(record, zone)

		if !matchesAny(rr, records, zone) {
			continue
		}

		err := p.getClient().DeleteRecord(ctx, zone, client.DNSRecord{Type: record.Type, Name: record.Name, Value: record.Value})

		if errors.Is(err, client.ErrRecordNotFound) {
			continue
		}

		if err != nil {
			return ret, err
		}

		ret = append(ret, typed(rr))
	}

	return ret, nil
}

// ListZones returns all domains of the account.
func (p *Provider) ListZones(ctx context.Context) ([]libdns.Zone, error) {

	domains, err := p.getClient().Domains(ctx)

	if err != nil {
		return nil, err
	}

	var zones = make([]libdns.Zone, len(domains))

	for i, domain := range domains {
		zones[i] = libdns.Zone{Name: fqdn(domain.Domain)}
	}

	return zones, nil
}

func fqdn(name string) string {
	return strings.TrimSuffix(name, ".") + "."
}

// Interface guards
var (
	_ client.ApiClientConfig = (*Provider)(nil)
	_ libdns.RecordGetter    = (*Provider)(nil)
	_ libdns.RecordAppender  = (*Provider)(nil)
	_ libdns.RecordSetter    = (*Provider)(nil)
	_ libdns.RecordDeleter   = (*Provider)(nil)
	_ libdns.ZoneLister      = (*Provider)(nil)
)
