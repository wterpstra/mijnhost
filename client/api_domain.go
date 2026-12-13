package client

import (
	"context"
	"errors"
	"net/http"
)

type Domain struct {
	Id          int      `json:"id"`
	Domain      string   `json:"domain"`
	RenewalDate string   `json:"renewal_date"`
	Status      string   `json:"status"`
	StatusId    int      `json:"status_id"`
	Tags        []string `json:"tags"`
}

// Domains returns all domains of the account.
func (a *ApiClient) Domains(ctx context.Context) ([]Domain, error) {

	var object struct {
		Data *struct {
			Domains []Domain `json:"domains"`
		} `json:"data"`
	}

	if err := a.fetch(ctx, http.MethodGet, "domains", nil, &object); err != nil {
		return nil, err
	}

	if object.Data == nil {
		return nil, errors.New("mijn.host: response without data")
	}

	return object.Data.Domains, nil
}
