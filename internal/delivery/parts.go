package delivery

import (
	"bytes"
	"fmt"
	"os"

	"golang.org/x/sys/unix"

	"github.com/overfin/server/internal/files"
)

// input is a copy's file as ffmpeg's input: its descriptor 3. A stacked
// film's (several files, CD1 and CD2) is its parts read as one, by
// ffmpeg's concat demuxer: descriptor 3 is then a list Overfin writes, in
// memory, naming the parts by their descriptors, 4 on. The concat
// demuxer and the parts' own one are the only demuxers ffmpeg may use
// (-format_whitelist, which the list's parts inherit), every part sniffed
// as that one, none starting with an ID3 tag: ffmpeg skips such a tag
// before it guesses a type, and no part can then be read as a concat list
// of its own, whose relative names would reach other files Overfin holds
// open (rule 142).
type input struct {
	// File is the first part: the one the copy's fingerprint is of.
	*files.File
	more []*files.File
	list *os.File
}

// Close closes every file of the input.
func (in *input) Close() error {
	err := in.File.Close()
	for _, f := range in.more {
		f.Close()
	}
	if in.list != nil {
		in.list.Close()
	}
	return err
}

// descriptors are ffmpeg's extra files, from its descriptor 3.
func (in *input) descriptors() []*os.File {
	if in.list == nil {
		return []*os.File{in.File.File}
	}
	out := []*os.File{in.list, in.File.File}
	for _, f := range in.more {
		out = append(out, f.File)
	}
	return out
}

// startsWithID3 says whether a file's first bytes are an ID3v2 tag's.
func startsWithID3(head []byte) bool {
	return bytes.HasPrefix(head, []byte("ID3"))
}

// concatList writes the list of the parts, at descriptors 4 on, each with
// its length (ms): without them, ffmpeg's concat demuxer seeks nowhere.
func concatList(lengths []int64) (*os.File, error) {
	fd, err := unix.MemfdCreate("parts", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "parts")
	var b bytes.Buffer
	b.WriteString("ffconcat version 1.0\n")
	for i, ms := range lengths {
		fmt.Fprintf(&b, "file 'file:/proc/self/fd/%d'\nduration %d.%03d\n", 4+i, ms/1000, ms%1000)
	}
	if _, err := f.Write(b.Bytes()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
