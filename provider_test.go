package mijnhost

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/pbergman/http-client-utils"
	"github.com/pbergman/libdns-provider/test"
)

func TestProvider_Unmarshall(t *testing.T) {
	var object *Provider
	var buf = `{
"api_key": "testkey",
"base_uri": "http://127.0.0.1:8080",
"debug_level": 2
}`

	if err := json.Unmarshal([]byte(buf), &object); err != nil {
		t.Fatal(err)
	}

	if object.GetApiKey() != "testkey" {
		t.Fatalf("api key = %s; want %s", object.GetApiKey(), "testkey")
	}

	if object.GetBaseUri().String() != "http://127.0.0.1:8080" {
		t.Fatalf("base uri = %s; want %s", object.GetBaseUri().String(), "http://127.0.0.1:8080")
	}

	if object.DebugOutputLevel() != clientutils.OutputVeryVerbose {
		t.Fatalf("expected debug to be 2 got %d", object.DebugOutputLevel())
	}
}

// TestProvider runs the libdns test suite against the real API. It creates and
// deletes records, so it only runs for the zones named in ZONE. Without ZONE the
// suite would use every domain of the account.
func TestProvider(t *testing.T) {

	if os.Getenv("API_KEY") == "" || os.Getenv("ZONE") == "" {
		t.Skip("set API_KEY and ZONE to test against the real API")
	}

	var object = &Provider{
		ApiKey: os.Getenv("API_KEY"),
	}

	if _, ok := os.LookupEnv("DEBUG"); ok {
		if x, ok := strconv.Atoi(os.Getenv("DEBUG")); ok == nil {
			object.DebugLevel = clientutils.OutputLevel(x)
		}
	}

	test.RunProviderTests(t, object, test.TestAll)
}
