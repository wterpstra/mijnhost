package client

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var (
	// ErrRecordExists is returned when adding a value that the record set
	// already has.
	ErrRecordExists = errors.New("mijn.host: DNS record already exists")
	// ErrRecordNotFound is returned when deleting a record that does not exist.
	ErrRecordNotFound = errors.New("mijn.host: DNS record not found")
)

type status struct {
	Status            int    `json:"status"`
	StatusDescription string `json:"status_description"`
}

// APIError is a request that the API refused.
type APIError struct {
	Code        int
	Description string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("mijn.host: %s (status %d)", e.Description, e.Code)
}

func (e *APIError) Is(target error) bool {
	switch target {
	case ErrRecordExists:
		return isExistsMessage(e.Description)
	case ErrRecordNotFound:
		return e.Code == http.StatusNotFound && strings.Contains(strings.ToLower(e.Description), "record not found")
	}

	return false
}

func isExistsMessage(description string) bool {
	return strings.Contains(strings.ToLower(description), "record already exists")
}
