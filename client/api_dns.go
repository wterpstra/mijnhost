package client

import (
	"context"
	"errors"
	"net/http"
)

type DNSRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
	// TTL in seconds. Left out, a record set keeps its TTL, or gets 3600 when
	// it is new.
	TTL int `json:"ttl,omitempty"`
	// OldValue is the value to replace, only used by UpdateRecord.
	OldValue string `json:"old_value,omitempty"`
}

type recordPayload struct {
	Record DNSRecord `json:"record"`
}

// GetRecords returns all records of a zone.
func (a *ApiClient) GetRecords(ctx context.Context, zone string) ([]DNSRecord, error) {

	var object struct {
		Data *struct {
			Records []DNSRecord `json:"records"`
		} `json:"data"`
	}

	if err := a.fetch(ctx, http.MethodGet, dnsPath(zone), nil, &object); err != nil {
		return nil, err
	}

	if object.Data == nil {
		return nil, errors.New("mijn.host: response without data")
	}

	return object.Data.Records, nil
}

// AddRecord adds one value to a record set.
func (a *ApiClient) AddRecord(ctx context.Context, zone string, record DNSRecord) error {
	return a.fetch(ctx, http.MethodPost, dnsPath(zone), recordPayload{record}, nil)
}

// UpdateRecord replaces the value record.OldValue of a record set.
func (a *ApiClient) UpdateRecord(ctx context.Context, zone string, record DNSRecord) error {
	return a.fetch(ctx, http.MethodPatch, dnsPath(zone), recordPayload{record}, nil)
}

// DeleteRecord deletes one value from a record set.
func (a *ApiClient) DeleteRecord(ctx context.Context, zone string, record DNSRecord) error {
	return a.fetch(ctx, http.MethodDelete, dnsPath(zone), recordPayload{record}, nil)
}
