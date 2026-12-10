package dir

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"uuid"

	"github.com/valyala/bytebufferpool"

	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/support/filelock"
	"github.com/gfx-labs/towa/src/transcript"
)

// Fork creates the session meta describes with source's history, or its
// first to entries, and stored content. The new session has the log format
// of its source.
//
// The log is copied. Stored content is hard linked: it is named by its hash
// and never rewritten, so a link is a copy that takes no space, and deleting
// either session leaves the other's content in place. On a file system that
// cannot link the two directories the content is copied instead.
func (s *Store) Fork(ctx context.Context, source uuid.UUID, meta store.Meta, to int) error {
	if to < 0 {
		return fmt.Errorf("store/dir: fork of session %s: %d entries", source, to)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.build(ctx, meta, func(building string) error {
		// build holds the root lock first, as Delete does. Acquiring the
		// source's log first would invert that order.
		h, err := s.openLog(source, os.O_RDONLY, filelock.Shared)
		if err != nil {
			return err
		}
		defer h.Close() //nolint:errcheck // Read only: closing drops the lock.
		info, err := h.file.Stat()
		if err != nil {
			return err
		}
		end, err := h.format.end(h.file, info.Size())
		if err != nil {
			return err
		}
		if end != info.Size() {
			return &TornError{Path: h.file.Name(), Offset: end, Size: info.Size()}
		}
		path := logPath(building, h.format)
		if to == 0 {
			err = s.copyFile(ctx, path, io.NewSectionReader(h.file, 0, end))
		} else {
			err = s.writePrefix(ctx, path, h.format, h.file, end, to)
		}
		if err != nil {
			return err
		}
		return s.forkBlobs(ctx, filepath.Join(s.SessionDir(source), blobsName), filepath.Join(building, blobsName))
	})
}

// writePrefix creates path with the first to entries of the log in f that
// ends at end. Each prompt starts a record, as a turn's first Append does,
// so a later read decodes no more than it would from the source.
func (s *Store) writePrefix(ctx context.Context, path string, format logFormat, f *os.File, end int64, to int) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	err = func() error {
		lines, record := bytebufferpool.Get(), bytebufferpool.Get()
		defer bytebufferpool.Put(lines)
		defer bytebufferpool.Put(record)
		count, compaction, copied := 0, false, 0
		flush := func() error {
			if count == 0 {
				return nil
			}
			record.Reset()
			if err := format.frame(record, lines.B, count, compaction); err != nil {
				return err
			}
			if _, err := out.Write(record.B); err != nil {
				return err
			}
			lines.Reset()
			count, compaction = 0, false
			return nil
		}
		for entry, err := range format.history(f, end, store.Range{To: to}) {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.Prompt() {
				if err := flush(); err != nil {
					return err
				}
			}
			// The entry is valid only until the next one is read: encode it now.
			holds, err := encodeLines(lines, []transcript.Entry{entry})
			if err != nil {
				return err
			}
			count, compaction, copied = count+1, compaction || holds, copied+1
		}
		if copied < to {
			return fmt.Errorf("store/dir: fork of %d entries from a log of %d", to, copied)
		}
		if err := flush(); err != nil {
			return err
		}
		return s.sync(out)
	}()
	return errors.Join(err, out.Close())
}

// forkBlobs gives the directory to every blob in from.
func (s *Store) forkBlobs(ctx context.Context, from, to string) error {
	blobs, err := os.ReadDir(from)
	if errors.Is(err, fs.ErrNotExist) {
		// The source never stored any content.
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.Mkdir(to, dirMode); err != nil {
		return err
	}
	link := true
	for _, blob := range blobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Only whole content has a digest for a name: a PutBlob that is
		// still writing has a temporary one.
		if _, err := blobName(hashPrefix + blob.Name()); err != nil {
			continue
		}
		src, dst := filepath.Join(from, blob.Name()), filepath.Join(to, blob.Name())
		if link {
			err := os.Link(src, dst)
			if err == nil {
				continue
			}
			if !cannotLink(err) {
				return err
			}
			link = false
		}
		content, err := openRead(from, blob.Name())
		if err != nil {
			return err
		}
		err = s.copyFile(ctx, dst, content)
		if err = errors.Join(err, content.Close()); err != nil {
			return err
		}
	}
	return s.syncDir(to)
}

// copyFile creates path with content and makes it durable.
func (s *Store) copyFile(ctx context.Context, path string, content io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, &ctxReader{ctx: ctx, r: content})
	if err == nil {
		err = s.sync(f)
	}
	return errors.Join(err, f.Close())
}
