package r2

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// FolderFile is a file of a folder, by its path in there with slashes.
type FolderFile struct {
	Path string
	// Size is -1 when nobody knows it, as on Android when the app that provides the file does not say.
	Size int64
}

// FolderContents is what ReadFolder found.
type FolderContents struct {
	// Files can be uploaded.
	Files []FolderFile
	// TooLarge are over MaxUpload.
	TooLarge []FolderFile
	// Links are the symbolic links, which are not followed: one could lead out of the folder, or around in it for ever.
	Links []string
}

// ReadFolder looks through a folder, os.DirFS("dist") for one on disk, for what UploadFolder can send. It leaves out every .DS_Store, and what is neither a file nor a folder.
func ReadFolder(ctx context.Context, folder fs.FS) (FolderContents, error) {
	var c FolderContents
	err := fs.WalkDir(folder, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		switch {
		case err != nil:
			return err
		case path.Base(name) == ".DS_Store":
		case entry.Type()&fs.ModeSymlink != 0:
			c.Links = append(c.Links, name)
		case entry.Type().IsRegular():
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if f := (FolderFile{name, info.Size()}); f.Size > MaxUpload {
				c.TooLarge = append(c.TooLarge, f)
			} else {
				c.Files = append(c.Files, f)
			}
		}
		return nil
	})
	return c, err
}

// Taken returns the paths of those files whose keys, prefix and then the path, the bucket has already.
func (c *Client) Taken(ctx context.Context, accountID string, bucket Ref, prefix string, files []FolderFile) ([]string, error) {
	left := make([]string, len(files))
	for i, f := range files {
		left[i] = f.Path
	}
	slices.Sort(left)
	var taken []string
	q := Query{Prefix: prefix}
	for pages := 1; len(left) > 0; pages++ {
		l, err := c.Objects(ctx, accountID, bucket, q)
		if err != nil {
			return nil, err
		}
		for _, o := range l.Objects {
			at := strings.TrimPrefix(o.Key, prefix)
			i, there := slices.BinarySearch(left, at)
			if there {
				taken = append(taken, at)
				i++
			}
			// The keys come in order too.
			left = left[i:]
		}
		if q.Cursor = l.Cursor; q.Cursor == "" {
			break
		}
		if pages < len(left) {
			continue
		}
		// Few files among very many objects: asking for each takes fewer requests than the rest of the list.
		for _, p := range left {
			there, err := c.Exists(ctx, accountID, bucket, prefix+p)
			if err != nil {
				return nil, err
			}
			if there {
				taken = append(taken, p)
			}
		}
		break
	}
	return taken, nil
}

// FolderUpload is the files of a folder to store.
type FolderUpload struct {
	Folder fs.FS
	// Files are those to send, as ReadFolder returned them or some of them.
	Files []FolderFile
	// Prefix goes before each file's path to make its key: "images/" stores logo.svg as images/logo.svg. Objects already there are replaced.
	Prefix string
	// StorageClass is the bucket's own when empty.
	StorageClass string
	// Progress, when set, is called as the upload goes, by one goroutine at a time.
	Progress func(FolderProgress)
}

// FolderProgress is how far an UploadFolder is.
type FolderProgress struct {
	// Files are stored, and Failed are not.
	Files, Failed int
	// Sent are the bytes of the files so far, those that failed counted whole.
	Sent int64
}

// FolderError is an UploadFolder that could not store all files. The others are in the bucket.
type FolderError struct{ Failed []FileError }

// FileError is why one of the files is not stored.
type FileError struct {
	FolderFile
	Err error
}

func (e *FolderError) Error() string {
	first := e.Failed[0]
	if n := len(e.Failed) - 1; n > 0 {
		return fmt.Sprintf("%s and %d more were not uploaded: %v", first.Path, n, first.Err)
	}
	return fmt.Sprintf("%s was not uploaded: %v", first.Path, first.Err)
}

// Unwrap returns why each file failed.
func (e *FolderError) Unwrap() []error {
	all := make([]error, len(e.Failed))
	for i, f := range e.Failed {
		all[i] = f.Err
	}
	return all
}

// parallel is how many files go at once, and how many names are asked about.
const parallel = 3

// UploadFolder stores files of a folder, a few at a time, and goes on after one that fails: a *FolderError then has those that did, to be sent again as its Files. What would fail for every file, such as too many requests, fails the rest without sending them. Cloudflare takes 1,200 requests in five minutes, one for each file, which Config.Pace of the session keeps to.
func (c *Client) UploadFolder(ctx context.Context, accountID string, bucket Ref, u FolderUpload) error {
	var (
		mu     sync.Mutex
		now    FolderProgress
		failed []FileError
		halted error
	)
	report := func() {
		if u.Progress != nil {
			u.Progress(now)
		}
	}
	send := func(f FolderFile) {
		mu.Lock()
		err := halted
		mu.Unlock()
		sent, over := int64(0), false
		if err == nil {
			err = c.uploadFrom(ctx, accountID, bucket, u, f.Path, func(n int64) {
				mu.Lock()
				defer mu.Unlock()
				// What sends the file may still read a piece of it after its request failed.
				if !over {
					now.Sent, sent = now.Sent+n-sent, n
					report()
				}
			})
		}
		mu.Lock()
		defer mu.Unlock()
		over = true
		if f.Size >= 0 {
			now.Sent += f.Size - sent
		}
		if err == nil {
			now.Files++
		} else {
			now.Failed++
			failed = append(failed, FileError{f, err})
			if everyFile(err) {
				halted = err
			}
		}
		report()
	}
	next := make(chan FolderFile)
	var workers sync.WaitGroup
	for range parallel {
		workers.Go(func() {
			for f := range next {
				send(f)
			}
		})
	}
	for _, f := range u.Files {
		if ctx.Err() != nil {
			break
		}
		next <- f
	}
	close(next)
	workers.Wait()
	switch {
	case ctx.Err() != nil && now.Files < len(u.Files):
		return ctx.Err()
	case len(failed) > 0:
		slices.SortFunc(failed, func(a, b FileError) int { return cmp.Compare(a.Path, b.Path) })
		return &FolderError{failed}
	}
	return nil
}

func (c *Client) uploadFrom(ctx context.Context, accountID string, bucket Ref, u FolderUpload, name string, progress func(int64)) error {
	f, err := u.Folder.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	// The file may have changed since the folder was read.
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	if size < 0 {
		// Cloudflare wants the size first, so a file of unknown size is read once to know.
		if size, err = io.Copy(io.Discard, io.LimitReader(f, MaxUpload+1)); err != nil {
			return err
		}
		if f, err = u.Folder.Open(name); err != nil {
			return err
		}
		defer f.Close()
	}
	_, err = c.Upload(ctx, accountID, bucket, Upload{Key: u.Prefix + name, Body: f, Size: size, StorageClass: u.StorageClass, Progress: progress})
	return err
}

// everyFile reports whether what failed one file would fail the others of its bucket too.
func everyFile(err error) bool {
	switch session.KindOf(err) {
	// What is not found is the bucket: an object need not be there to be stored.
	case session.KindSignedOut, session.KindForbidden, session.KindNotFound, session.KindRateLimited, session.KindReadOnly:
		return true
	}
	return errors.Is(err, ErrCatalog)
}
