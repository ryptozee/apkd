// SPDX-License-Identifier: GPL-3.0-or-later

package server

import "io"

// holdbackSize is how much of a download's tail is kept back until every
// file has been verified. Any non-zero amount is enough: a client that never
// receives the last bytes cannot mistake a rejected download for a whole one.
const holdbackSize = 32 << 10

// holdback passes writes through to w, but always withholds the last n
// bytes written. release sends them. If the download fails verification,
// the handler aborts instead, and the client never gets a complete body,
// even when Content-Length was already sent.
type holdback struct {
	w    io.Writer
	n    int
	tail []byte
}

func newHoldback(w io.Writer, n int) *holdback {
	return &holdback{w: w, n: n, tail: make([]byte, 0, 2*n)}
}

func (h *holdback) Write(p []byte) (int, error) {
	written := len(p)
	// Bytes beyond the last n of (tail + p) can go out now.
	if over := len(h.tail) + len(p) - h.n; over > 0 {
		fromTail := min(over, len(h.tail))
		if _, err := h.w.Write(h.tail[:fromTail]); err != nil {
			return 0, err
		}
		h.tail = append(h.tail[:0], h.tail[fromTail:]...)
		if fromP := over - fromTail; fromP > 0 {
			if _, err := h.w.Write(p[:fromP]); err != nil {
				return 0, err
			}
			p = p[fromP:]
		}
	}
	h.tail = append(h.tail, p...)
	return written, nil
}

// release writes the withheld tail.
func (h *holdback) release() error {
	_, err := h.w.Write(h.tail)
	h.tail = h.tail[:0]
	return err
}
