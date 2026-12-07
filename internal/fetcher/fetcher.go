package fetcher

import (
	"context"

	"github.com/nlewo/comin/pkg/protobuf"
)

// Fetcher polls configured remotes and publishes Fetched events.
// A process uses exactly one fetcher type at a time (git or niks3).
type Fetcher interface {
	Start(ctx context.Context)
	IsFetching() bool
	TriggerFetch(remotes []string)
	GetState() *protobuf.Fetcher
}
