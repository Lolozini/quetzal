package fileops

import (
	"encoding/binary"
	"errors"
	"io"
)

// Framed, as the last argument of an operation that sends a file, makes it send
// its output in frames, ended by one that says whether it is whole.
//
// An exec does not tell when the end of its output is lost: the command exits,
// the connection closes, and what a slow reader had yet to take goes with it,
// under a success. With frames the reader knows what is missing. It holds the
// command's input open until the last one: Run reads its input to the end
// before it returns, so the connection outlives the output.
const Framed = "--framed"

const (
	maxFrame    = 1 << 20
	frameWhole  = 0
	frameFailed = 1<<32 - 1
)

// ErrCutShort is an output that ended before its last frame.
var ErrCutShort = errors.New("the output was cut short")

type frameWriter struct{ w io.Writer }

func (f frameWriter) Write(p []byte) (n int, err error) {
	for len(p) > 0 {
		part := p[:min(len(p), maxFrame)]
		if err := f.mark(uint32(len(part))); err != nil {
			return n, err
		}
		m, err := f.w.Write(part)
		n += m
		if err != nil {
			return n, err
		}
		p = p[len(part):]
	}
	return n, nil
}

func (f frameWriter) mark(v uint32) error {
	_, err := f.w.Write(binary.BigEndian.AppendUint32(nil, v))
	return err
}

// Unframer passes on to W the contents of the frames written to it, and calls
// End once at the last one.
type Unframer struct {
	W   io.Writer
	End func()

	head  []byte // of the frame to come
	left  uint32 // of the frame under way
	ended bool
	whole bool
}

func (u *Unframer) Write(p []byte) (n int, err error) {
	for len(p) > 0 {
		if u.ended {
			return n, errors.New("output after its last frame")
		}
		if u.left > 0 {
			part := p[:min(uint64(len(p)), uint64(u.left))]
			m, err := u.W.Write(part)
			n += m
			u.left -= uint32(m)
			if err != nil {
				return n, err
			}
			p = p[len(part):]
			continue
		}
		took := min(4-len(u.head), len(p))
		u.head = append(u.head, p[:took]...)
		n, p = n+took, p[took:]
		if len(u.head) < 4 {
			continue
		}
		size := binary.BigEndian.Uint32(u.head)
		u.head = u.head[:0]
		switch {
		case size == frameWhole || size == frameFailed:
			u.ended, u.whole = true, size == frameWhole
			u.End()
		case size > maxFrame:
			return n, errors.New("output that is not in frames")
		default:
			u.left = size
		}
	}
	return n, nil
}

// Err is nil when all of the output came, and the operation had no failure to
// report.
func (u *Unframer) Err() error {
	if !u.whole {
		return ErrCutShort
	}
	return nil
}
