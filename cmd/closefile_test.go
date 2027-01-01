package cmd

import (
	"errors"
	"testing"
)

type closer struct{ err error }

func (c closer) Close() error { return c.err }

func TestCloseInto(t *testing.T) {
	write, closing := errors.New("write"), errors.New("close")
	for _, tc := range []struct {
		name              string
		prior, cerr, want error
	}{
		{"clean", nil, nil, nil},
		{"close fails", nil, closing, closing},
		{"the earlier error wins", write, closing, write},
		{"a clean close keeps the earlier error", write, nil, write},
	} {
		err := tc.prior
		closeInto(closer{tc.cerr}, &err)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}
