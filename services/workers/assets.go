package workers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

// Assets are the files a Worker serves as they are, such as a site's pages, styles and images.
type Assets struct {
	// Files hold them, each served at its path: os.DirFS("dist") for a directory. A _headers and a _redirects at the top are not served but followed, as Wrangler does. Everything else is public, dotfiles included, unless Ignore leaves it out.
	Files fs.FS
	// Ignore reports whether to leave out a file or a whole directory, by its path in Files. It is needed when the top has an .assetsignore, which this package does not read, or a _worker.js, which is a server's code: without it they fail with ErrIgnore.
	Ignore func(name string) bool
	// Binding is the name the script reaches the files by in its env, such as "ASSETS". Empty gives it none.
	Binding string
	// HTMLHandling is "auto-trailing-slash", Cloudflare's own when empty, "force-trailing-slash", "drop-trailing-slash" or "none".
	HTMLHandling string
	// NotFoundHandling answers what no file is for: "single-page-application" by /index.html, "404-page" by the nearest 404.html, and "none", Cloudflare's own when empty, by the script or an empty 404.
	NotFoundHandling string
	// WorkerFirst are the paths the script answers even where there is a file, such as "/api/*", or "!/docs/*" for an exception. "/*" is all of them.
	WorkerFirst []string
}

// ErrIgnore is for a directory with an .assetsignore or a _worker.js and no Assets.Ignore: uploading all of it could make public what was meant to stay private.
var ErrIgnore = errors.New("the assets have an .assetsignore or a _worker.js, so say which files to leave out")

// maxAsset is the largest file Cloudflare serves.
const maxAsset = 25 << 20

// Files at the top of the assets that say how to serve them.
const (
	headersFile   = "_headers"
	redirectsFile = "_redirects"
	ignoreFile    = ".assetsignore"
	workerFile    = "_worker.js"
)

// asset is a file as the manifest has it.
type asset struct {
	Hash string `json:"hash"`
	Size int    `json:"size"`
}

// assetTypes are the types of a site's usual files. The system's own table, which package mime reads, lacks some of them and has others wrong on some machines.
var assetTypes = map[string]string{
	".css": "text/css; charset=utf-8", ".htm": "text/html; charset=utf-8", ".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".json": "application/json", ".map": "application/json", ".md": "text/markdown; charset=utf-8", ".svg": "image/svg+xml", ".txt": "text/plain; charset=utf-8", ".wasm": "application/wasm",
	".webmanifest": "application/manifest+json", ".xml": "text/xml; charset=utf-8", ".otf": "font/otf", ".ttf": "font/ttf", ".woff": "font/woff", ".woff2": "font/woff2",
}

// assetType is the Content-Type a file is served with. "application/null" has Cloudflare send none.
func assetType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if t := assetTypes[ext]; t != "" {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" {
		return t
	}
	return "application/null"
}

// hashAsset names a file's content and type: Cloudflare keeps the type it was first uploaded with, so the same bytes under another type are another file. Any 32 hexadecimal digits do. Wrangler's are BLAKE3's, so what it uploaded goes up once more.
func hashAsset(name string, content []byte) string {
	h := sha256.New()
	h.Write([]byte(assetType(name) + "\x00"))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// manifest lists the files to serve by their paths, from "/". It reads each, but keeps none.
func (a *Assets) manifest(ctx context.Context) (map[string]asset, error) {
	files := map[string]asset{}
	err := fs.WalkDir(a.Files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch name {
		case ".", headersFile, redirectsFile:
			return nil
		case ignoreFile, workerFile:
			if a.Ignore == nil {
				return ErrIgnore
			}
			if name == ignoreFile {
				return nil
			}
		}
		if a.Ignore != nil && a.Ignore(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// Stat follows a link, where the entry is the link itself.
		info, err := fs.Stat(a.Files, name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > maxAsset {
			return fmt.Errorf("%s is larger than the 25 MiB Cloudflare takes", name)
		}
		content, err := fs.ReadFile(a.Files, name)
		if err != nil {
			return err
		}
		files["/"+name] = asset{Hash: hashAsset(name, content), Size: len(content)}
		return nil
	})
	if err == nil && len(files) == 0 {
		err = errors.New("there are no assets to upload")
	}
	return files, err
}

// config is how Cloudflare serves the files.
func (a *Assets) config() (map[string]any, error) {
	config := map[string]any{}
	for _, name := range []string{headersFile, redirectsFile} {
		text, err := fs.ReadFile(a.Files, name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if len(text) > 0 {
			config[name] = string(text)
		}
	}
	if a.HTMLHandling != "" {
		config["html_handling"] = a.HTMLHandling
	}
	if a.NotFoundHandling != "" {
		config["not_found_handling"] = a.NotFoundHandling
	}
	if len(a.WorkerFirst) > 0 {
		config["run_worker_first"] = a.WorkerFirst
	}
	return config, nil
}

// uploadAssets sends the files Cloudflare does not have yet, and returns the token that attaches all of them to a version of script. Files that went up before a failure are not sent again the next time.
func (c *Client) uploadAssets(ctx context.Context, accountID, script string, a *Assets) (token string, err error) {
	files, err := a.manifest(ctx)
	if err != nil {
		return "", err
	}
	var upload struct {
		// JWT signs the uploads, or is the token itself when there is nothing to send.
		JWT string `json:"jwt"`
		// Buckets are the hashes to send, those of a request together.
		Buckets [][]string `json:"buckets"`
	}
	if err := c.session.JSON(ctx, http.MethodPost, scriptPath(accountID, script, "assets-upload-session"), nil, map[string]any{"manifest": files}, &upload); err != nil {
		return "", err
	}
	if len(upload.Buckets) == 0 {
		token = upload.JWT
	}
	names := map[string]string{}
	for p, f := range files {
		names[f.Hash] = p[1:]
	}
	service := cfworkers.NewAssetUploadService(c.session.WithToken(upload.JWT).Options()...)
	for _, bucket := range upload.Buckets {
		contentType, body, err := a.bucket(bucket, names)
		if err != nil {
			return "", err
		}
		// The SDK's own form leaves out the files' types.
		params := cfworkers.AssetUploadNewParams{AccountID: sdk.String(accountID)}
		params.Base64.Value, params.Base64.Present = cfworkers.AssetUploadNewParamsBase64True, true
		done, err := service.New(ctx, params, option.WithRequestBody(contentType, body))
		if err != nil {
			return "", err
		}
		// Only the answer to the last one has it.
		if done.JWT != "" {
			token = done.JWT
		}
	}
	if token == "" {
		return "", errors.New("Cloudflare did not confirm the upload of the assets")
	}
	return token, nil
}

// bucket is the form that uploads the files of hashes.
func (a *Assets) bucket(hashes []string, names map[string]string) (contentType string, body []byte, err error) {
	var buffer bytes.Buffer
	form := multipart.NewWriter(&buffer)
	for _, hash := range hashes {
		name, ok := names[hash]
		if !ok {
			return "", nil, errors.New("Cloudflare asked for a file that is not among the assets")
		}
		content, err := fs.ReadFile(a.Files, name)
		if err != nil {
			return "", nil, err
		}
		// Later uploads would be served what is stored under this hash now.
		if hashAsset(name, content) != hash {
			return "", nil, fmt.Errorf("%s changed while it was uploaded", name)
		}
		part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {multipart.FileContentDisposition(hash, hash)}, "Content-Type": {assetType(name)}})
		encoder := base64.NewEncoder(base64.StdEncoding, part)
		_, _ = encoder.Write(content)
		_ = encoder.Close()
	}
	if err := form.Close(); err != nil {
		return "", nil, err
	}
	return form.FormDataContentType(), buffer.Bytes(), nil
}
