package executor

import (
	"context"
	"testing"

	"github.com/nlewo/comin/pkg/protobuf"
	"github.com/stretchr/testify/assert"
)

func TestNiks3EvalReturnsStorePathAndEmptyMachineId(t *testing.T) {
	n, err := NewNiks3()
	assert.NoError(t, err)

	drvPath, outPath, machineId, err := n.Eval(
		context.Background(),
		&protobuf.Source{
			Source: &protobuf.Source_Niks3{
				Niks3: &protobuf.PinInfo{
					Name:      "main",
					StorePath: "/nix/store/abc-system",
					Operation: "switch",
				},
			},
		},
		nopWriteCloser{},
		nopWriteCloser{},
	)
	assert.NoError(t, err)
	assert.Empty(t, drvPath)
	assert.Equal(t, "/nix/store/abc-system", outPath)
	assert.Empty(t, machineId)
}

func TestNiks3EvalRejectsMissingSource(t *testing.T) {
	n, err := NewNiks3()
	assert.NoError(t, err)
	_, _, _, err = n.Eval(context.Background(), &protobuf.Source{}, nopWriteCloser{}, nopWriteCloser{})
	assert.Error(t, err)
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }
