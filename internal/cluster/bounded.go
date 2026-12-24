package cluster

import (
	"errors"
	"fmt"
	"io"
	"net/http"
)

// MaxResponse is how much one answer of a remote cluster may weigh once
// decompressed. The panel keeps such an answer whole in memory; a list of
// thousands of pods is a few tens of MiB.
const MaxResponse = 64 << 20

// ErrResponseTooLarge ends the reading of an answer past MaxResponse.
var ErrResponseTooLarge = fmt.Errorf("the cluster answered with more than %d MiB", MaxResponse>>20)

// ErrRedirected refuses an answer that sends the panel elsewhere. An API server
// has no reason to, and following it would hand the cluster's credentials to an
// address nobody registered.
var ErrRedirected = errors.New("the cluster answered with a redirect: put the API server's own address in the kubeconfig")

// boundedTransport holds what a remote cluster answers to MaxResponse. The
// transport below it has decompressed the body already.
type boundedTransport struct{ next http.RoundTripper }

func (t boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusSwitchingProtocols:
		return res, nil // exec, attach: the connection itself
	case res.StatusCode >= 300 && res.StatusCode < 400 && res.StatusCode != http.StatusNotModified:
		res.Body.Close()
		return nil, ErrRedirected
	}
	// A console or a watch is read as it comes, for as long as it lasts.
	if q := req.URL.Query(); isTrue(q.Get("follow")) || isTrue(q.Get("watch")) {
		return res, nil
	}
	res.Body = &boundedBody{ReadCloser: res.Body, left: MaxResponse}
	return res, nil
}

func isTrue(v string) bool { return v == "true" || v == "1" }

type boundedBody struct {
	io.ReadCloser
	left int64
}

func (b *boundedBody) Read(p []byte) (int, error) {
	// One byte past the limit tells an answer that ends there from one that
	// goes on.
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.left {
		n, err = int(b.left), ErrResponseTooLarge
	}
	b.left -= int64(n)
	return n, err
}
