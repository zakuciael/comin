package fetcher

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nlewo/comin/internal/broker"
	"github.com/nlewo/comin/internal/types"
	"github.com/nlewo/comin/pkg/protobuf"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestFetchPlainTextStorePath(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("  /nix/store/abc-hello  \n"))
	}))
	defer ts.Close()

	storePath, err := fetchPinStorePath(ts.URL)
	assert.NoError(t, err)
	assert.Equal(t, "/nix/store/abc-hello", storePath)
}

func TestFetchNonStorePathBody(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"store_path":"/nix/store/abc"}`))
	}))
	defer ts.Close()

	storePath, err := fetchPinStorePath(ts.URL)
	assert.Error(t, err)
	assert.Empty(t, storePath)
}

func TestFetchServerError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	storePath, err := fetchPinStorePath(ts.URL)
	assert.Error(t, err)
	assert.Empty(t, storePath)
}

func TestNiks3FetcherUpdateDetection(t *testing.T) {
	storePath := "/nix/store/path-1"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(storePath))
	}))
	defer ts.Close()

	bk := broker.New()
	bk.Start()

	config := types.Niks3Fetcher{
		Remotes: map[string]types.Niks3Remote{
			"main": {URL: ts.URL, Operation: types.OperationSwitch},
		},
	}
	f := NewNiks3Fetcher(config, bk)
	f.Start(t.Context())
	events := bk.Subscribe("niks3-update-test")

	// First successful fetch is an update
	f.TriggerFetch([]string{"main"})
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		e := <-events
		fetched := e.GetFetched()
		assert.NotNil(c, fetched)
		status := fetched.GetNiks3Status()
		assert.NotNil(c, status)
		assert.Len(c, status.Remotes, 1)
		assert.True(c, status.Remotes[0].Updated.GetValue())
		assert.True(c, status.Remotes[0].Fetched.GetValue())
		assert.Equal(c, "/nix/store/path-1", status.Remotes[0].Pininfo.StorePath)
		assert.Empty(c, status.Remotes[0].FetchErrorMsg)
	}, 5*time.Second, 100*time.Millisecond)

	// Identical path is not an update
	f.TriggerFetch([]string{"main"})
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		e := <-events
		fetched := e.GetFetched()
		assert.NotNil(c, fetched)
		status := fetched.GetNiks3Status()
		assert.NotNil(c, status)
		assert.False(c, status.Remotes[0].Updated.GetValue())
		assert.True(c, status.Remotes[0].Fetched.GetValue())
	}, 5*time.Second, 100*time.Millisecond)

	// Changed path is an update
	storePath = "/nix/store/path-2"
	f.TriggerFetch([]string{"main"})
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		e := <-events
		fetched := e.GetFetched()
		assert.NotNil(c, fetched)
		status := fetched.GetNiks3Status()
		assert.NotNil(c, status)
		assert.True(c, status.Remotes[0].Updated.GetValue())
		assert.Equal(c, "/nix/store/path-2", status.Remotes[0].Pininfo.StorePath)
	}, 5*time.Second, 100*time.Millisecond)
}

func TestNiks3FetcherFailedGetNoUpdate(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()

	bk := broker.New()
	bk.Start()
	config := types.Niks3Fetcher{
		Remotes: map[string]types.Niks3Remote{
			"main": {URL: ts.URL, Operation: types.OperationSwitch},
		},
	}
	f := NewNiks3Fetcher(config, bk)
	f.Start(t.Context())
	events := bk.Subscribe("niks3-fail-test")

	f.TriggerFetch([]string{"main"})
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		e := <-events
		fetched := e.GetFetched()
		assert.NotNil(c, fetched)
		status := fetched.GetNiks3Status()
		assert.NotNil(c, status)
		assert.False(c, status.Remotes[0].Updated.GetValue())
		assert.False(c, status.Remotes[0].Fetched.GetValue())
		assert.NotEmpty(c, status.Remotes[0].FetchErrorMsg)
		assert.Nil(c, status.Remotes[0].Pininfo)
	}, 5*time.Second, 100*time.Millisecond)
}

func TestSortUpdatedNiks3Remotes(t *testing.T) {
	remotes := []*protobuf.Niks3Remote{
		{Name: "zeta", Updated: wrapperspb.Bool(true), Pininfo: &protobuf.PinInfo{StorePath: "/nix/store/z", Operation: types.OperationTest}},
		{Name: "alpha", Updated: wrapperspb.Bool(true), Pininfo: &protobuf.PinInfo{StorePath: "/nix/store/a", Operation: types.OperationSwitch}},
		{Name: "beta", Updated: wrapperspb.Bool(true), Pininfo: &protobuf.PinInfo{StorePath: "/nix/store/b", Operation: types.OperationTest}},
		{Name: "gamma", Updated: wrapperspb.Bool(true), Pininfo: &protobuf.PinInfo{StorePath: "/nix/store/g", Operation: types.OperationSwitch}},
		{Name: "noop", Updated: wrapperspb.Bool(false)},
	}
	sorted := SortUpdatedNiks3Remotes(remotes)
	names := make([]string, len(sorted))
	for i, r := range sorted {
		names[i] = r.Name
	}
	assert.Equal(t, []string{"alpha", "gamma", "beta", "zeta"}, names)
}
