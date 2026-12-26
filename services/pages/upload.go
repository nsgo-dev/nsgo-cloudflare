package pages

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"strings"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfpages "github.com/cloudflare/cloudflare-go/v7/pages"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// CreateProject makes a project that takes uploads, by Upload or by Wrangler, and whose deployments of branch are Production. It can never be connected to a repository.
func (c *Client) CreateProject(ctx context.Context, accountID, name, branch string) (Project, error) {
	p, err := c.projects.New(ctx, cfpages.ProjectNewParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(name), ProductionBranch: cloudflare.F(branch)}, session.Once())
	if err != nil {
		return Project{}, err
	}
	return projectOf(p), nil
}

// Upload is a site to deploy as it is.
type Upload struct {
	// Files are served at their paths: os.DirFS("dist") for a folder. At the top, a _headers, a _redirects and a _routes.json say how, and a _worker.js answers instead, none of which is served. Left out are, as Wrangler does, a functions and a .wrangler at the top, and every node_modules, .git and .DS_Store, and unlike there also links to folders. Everything else is public, other hidden files included. A functions folder has to be built, which only Wrangler does.
	Files fs.FS
	// Branch says what is deployed: Production for the project's production branch, which is also what empty means, and a Preview for another.
	Branch string
	// Progress, when set, is told how many of the files that Cloudflare did not have yet it has now.
	Progress func(sent, total int)
}

const (
	// MaxFile is the largest file of an Upload in bytes, and MaxFiles the most it has.
	MaxFile  = 25 << 20
	MaxFiles = 20_000
)

// Requests that upload files have as much as Wrangler's.
const (
	batchBytes = 40 << 20
	batchFiles = 2000
)

var (
	// ErrNoFiles is for an Upload without a file to serve.
	ErrNoFiles = errors.New("there are no files to upload")
	// ErrTooManyFiles is for one with more than MaxFiles.
	ErrTooManyFiles = errors.New("there are more than 20,000 files, the most Cloudflare takes")
	// ErrWorkerFolder is for one whose _worker.js is a folder, which has to be built, as only Wrangler does.
	ErrWorkerFolder = errors.New("the _worker.js is a folder, which only Wrangler can deploy")
)

// TooLargeError is for a file larger than MaxFile.
type TooLargeError struct{ Name string }

func (e *TooLargeError) Error() string { return e.Name + " is larger than the 25 MiB Cloudflare takes" }

// workerFile and functionsFolder are what a site has for code of its own.
const (
	workerFile      = "_worker.js"
	functionsFolder = "functions"
)

// site is what there is in the Files of an Upload.
type site struct {
	// names are the files to serve, and parts those at the top that say how.
	names, parts []string
	size         int64
	// hidden is a file whose name says that it may not be meant for others, such as ".env", and linked a link to a folder, which is left out. index is whether there is a start page, and functions whether there is a folder that is left out though it has code.
	hidden, linked   string
	index, functions bool
}

func readSite(ctx context.Context, files fs.FS) (site, error) {
	var s site
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil || name == "." {
			return err
		}
		leave := func() error {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		switch path.Base(name) {
		case "node_modules", ".git", ".DS_Store":
			return leave()
		}
		switch name {
		case ".wrangler":
			return leave()
		case functionsFolder:
			if entry.IsDir() {
				s.functions = true
				return fs.SkipDir
			}
		case workerFile:
			if entry.IsDir() {
				return ErrWorkerFolder
			}
		}
		// Stat follows a link, where the entry is the link itself.
		info, err := fs.Stat(files, name)
		if err != nil {
			return err
		}
		if !entry.IsDir() && info.IsDir() && s.linked == "" {
			s.linked = name
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > MaxFile {
			return &TooLargeError{name}
		}
		switch name {
		case "_headers", "_redirects", "_routes.json", workerFile:
			s.parts = append(s.parts, name)
			return nil
		case "index.html":
			s.index = true
		}
		if s.hidden == "" && !strings.HasPrefix(name, ".well-known/") && (name[0] == '.' || strings.Contains(name, "/.")) {
			s.hidden = name
		}
		s.names, s.size = append(s.names, name), s.size+info.Size()
		if len(s.names) > MaxFiles {
			return ErrTooManyFiles
		}
		return nil
	})
	if err == nil && len(s.names) == 0 && len(s.parts) == 0 {
		err = ErrNoFiles
	}
	return s, err
}

// fileTypes are the types of a site's usual files. The system's own table, which package mime reads, lacks some of them and has others wrong on some machines.
var fileTypes = map[string]string{
	".css": "text/css; charset=utf-8", ".htm": "text/html; charset=utf-8", ".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".json": "application/json", ".map": "application/json", ".md": "text/markdown; charset=utf-8", ".svg": "image/svg+xml", ".txt": "text/plain; charset=utf-8", ".wasm": "application/wasm",
	".webmanifest": "application/manifest+json", ".xml": "text/xml; charset=utf-8", ".ico": "image/vnd.microsoft.icon", ".otf": "font/otf", ".ttf": "font/ttf", ".woff": "font/woff", ".woff2": "font/woff2",
}

// fileType is the Content-Type a file is served with.
func fileType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t := fileTypes[ext]; t != "" {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

// fileHash names a file's content and type, since Cloudflare keeps the type with the content. It takes any 32 hexadecimal digits; Wrangler's are BLAKE3's, so what that uploaded goes up once more.
func fileHash(name string, content []byte) string {
	h := sha256.New()
	h.Write([]byte(fileType(name) + "\x00"))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// uploader sends a project's files. Cloudflare takes them with a token of its own, which does not last long.
type uploader struct {
	client *Client
	path   string
	signed *session.Session
}

func (u *uploader) sign(ctx context.Context) error {
	var token struct {
		JWT string `json:"jwt"`
	}
	if err := u.client.session.JSON(ctx, http.MethodGet, u.path+"/upload-token", nil, nil, &token); err != nil {
		return err
	}
	u.signed = u.client.session.WithToken(token.JWT)
	return nil
}

// tokenRefused is the code for an upload whose token is no good, any more or at all.
const tokenRefused = 8000013

// send posts to the files' store, once more with a new token when the one it has ran out.
func (u *uploader) send(ctx context.Context, what string, in, out any) error {
	post := func() error {
		return u.signed.JSON(ctx, http.MethodPost, "pages/assets/"+what, nil, in, out)
	}
	err := post()
	refused := session.KindOf(err) == session.KindSignedOut
	if e, ok := session.AsAPIError(err); ok {
		for _, p := range e.Problems {
			refused = refused || p.Code == tokenRefused
		}
	}
	if refused {
		if err := u.sign(ctx); err != nil {
			return err
		}
		return post()
	}
	return err
}

// Upload deploys files as they are. Those that went up before a failure are not sent again the next time.
func (c *Client) Upload(ctx context.Context, accountID, project string, u Upload) (Deployment, error) {
	s, err := readSite(ctx, u.Files)
	if err != nil {
		return Deployment{}, err
	}
	manifest, named, hashes := map[string]string{}, map[string]string{}, []string{}
	for _, name := range s.names {
		if err := ctx.Err(); err != nil {
			return Deployment{}, err
		}
		content, err := fs.ReadFile(u.Files, name)
		if err != nil {
			return Deployment{}, err
		}
		hash := fileHash(name, content)
		manifest["/"+name] = hash
		if named[hash] == "" {
			named[hash] = name
			hashes = append(hashes, hash)
		}
	}
	up := &uploader{client: c, path: projectPath(accountID, project)}
	if len(hashes) > 0 {
		if err := up.files(ctx, u, hashes, named); err != nil {
			return Deployment{}, err
		}
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	list, err := json.Marshal(manifest)
	if err != nil {
		return Deployment{}, err
	}
	_ = form.WriteField("manifest", string(list))
	if u.Branch != "" {
		_ = form.WriteField("branch", u.Branch)
	}
	for _, name := range s.parts {
		content, err := fs.ReadFile(u.Files, name)
		if err != nil {
			return Deployment{}, err
		}
		// Without a file name Cloudflare ignores them, and says nothing.
		part, _ := form.CreateFormFile(name, name)
		_, _ = part.Write(content)
	}
	if err := form.Close(); err != nil {
		return Deployment{}, err
	}
	resp, err := c.session.Do(ctx, http.MethodPost, up.path+"/deployments", nil, form.FormDataContentType(), &body)
	if err != nil {
		return Deployment{}, err
	}
	var answer struct{ Result cfpages.Deployment }
	if err := session.Read(resp, &answer); err != nil {
		return Deployment{}, err
	}
	return deploymentOf(&answer.Result), nil
}

// files sends those of hashes that Cloudflare lacks. named has a file for each.
func (u *uploader) files(ctx context.Context, up Upload, hashes []string, named map[string]string) error {
	if err := u.sign(ctx); err != nil {
		return err
	}
	var missing []string
	if err := u.send(ctx, "check-missing", map[string]any{"hashes": hashes}, &missing); err != nil {
		return err
	}
	type file struct {
		Key      string            `json:"key"`
		Value    string            `json:"value"`
		Metadata map[string]string `json:"metadata"`
		Base64   bool              `json:"base64"`
	}
	var batch []file
	size, sent := 0, 0
	tell := func() {
		if up.Progress != nil {
			up.Progress(sent, len(missing))
		}
	}
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		var done struct {
			Failed []string `json:"unsuccessful_keys"`
		}
		if err := u.send(ctx, "upload", batch, &done); err != nil {
			return err
		}
		if len(done.Failed) > 0 {
			// Deployed all the same, they would answer with an error.
			return fmt.Errorf("Cloudflare did not take %d of the files, %s among them", len(done.Failed), named[done.Failed[0]])
		}
		sent += len(batch)
		batch, size = nil, 0
		tell()
		return nil
	}
	tell()
	for _, hash := range missing {
		name, ok := named[hash]
		if !ok {
			return errors.New("Cloudflare asked for a file that is not among those to upload")
		}
		content, err := fs.ReadFile(up.Files, name)
		if err != nil {
			return err
		}
		// Later uploads would be served what is stored under this hash now.
		if fileHash(name, content) != hash {
			return fmt.Errorf("%s changed while it was uploaded", name)
		}
		if size+len(content) > batchBytes || len(batch) == batchFiles {
			if err := flush(); err != nil {
				return err
			}
		}
		batch, size = append(batch, file{Key: hash, Value: base64.StdEncoding.EncodeToString(content), Metadata: map[string]string{"contentType": fileType(name)}, Base64: true}), size+len(content)
	}
	if err := flush(); err != nil {
		return err
	}
	// This only has Cloudflare keep the files for the next upload, so the deployment does not depend on it.
	_ = u.send(ctx, "upsert-hashes", map[string]any{"hashes": hashes}, nil)
	return ctx.Err()
}
