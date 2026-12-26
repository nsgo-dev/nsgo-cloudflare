package cftest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, imagesData) }

// imagesHash is the account's part of the addresses that images are delivered at.
const imagesHash = "Vi7wi5KSItxGFsWRG2Us6Q"

// imagesData answers Cloudflare Images: an account's pictures, the variants they are delivered in, and the pictures themselves, drawn as asked for.
func imagesData(s *Server) {
	type object = map[string]any
	// The newest are in front.
	var images []object
	variants := map[string]object{}
	addVariant := func(id, fit, metadata string, width, height int, public bool) {
		variants[id] = object{"id": id, "neverRequireSignedURLs": public, "options": object{"fit": fit, "metadata": metadata, "width": width, "height": height}}
	}
	addVariant("public", "scale-down", "none", 1366, 768, false)
	addVariant("thumbnail", "cover", "none", 320, 240, false)
	addVariant("avatar", "crop", "none", 96, 96, true)
	addVariant("hero", "cover", "copyright", 1920, 800, false)
	// A blur is set in the dashboard, and nothing but the raw options has it.
	addVariant("backdrop", "cover", "none", 640, 360, false)
	variants["backdrop"]["options"].(object)["blur"] = 40

	made := 0
	newID := func() string {
		made++
		return fmt.Sprintf("%08x-4c1e-4b7a-9d02-%012x", 0x2cdc28f0+made*7919, 0x5cd1f8a1e200+made*104729)
	}
	shown := func(i object) object {
		out := object{}
		for k, v := range i {
			out[k] = v
		}
		var names, addresses []string
		for name := range variants {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			addresses = append(addresses, "https://imagedelivery.net/"+imagesHash+"/"+i["id"].(string)+"/"+name)
		}
		out["variants"] = addresses
		return out
	}
	add := func(id, filename string, private bool, at time.Time) object {
		if id == "" {
			id = newID()
		}
		i := object{"id": id, "filename": filename, "creator": nil, "meta": object{}, "requireSignedURLs": private, "uploaded": at}
		images = append([]object{i}, images...)
		return i
	}
	for n, one := range []struct {
		id, filename, creator string
		private               bool
		meta                  object
	}{
		{"", "warehouse-2023.jpg", "", false, nil},
		{"", "team-photo.jpg", "people", false, object{"album": "about", "year": 2024}},
		{"", "invoice-stamp.png", "billing", true, nil},
		{"brand/logo", "logo.png", "design", false, object{"album": "brand"}},
		{"", "desk-lamp.jpg", "shop", false, object{"album": "products", "sku": "LAMP-02"}},
		{"", "office-chair.jpg", "shop", false, object{"album": "products", "sku": "CHAIR-11"}},
		{"", "standing-desk.jpg", "shop", false, object{"album": "products", "sku": "DESK-40"}},
		{"", "id-card-front.jpg", "people", true, nil},
		{"", "summer-sale.webp", "design", false, object{"album": "campaigns"}},
	} {
		i := add(one.id, one.filename, one.private, demoTime.Add(-time.Duration(240-n*26)*time.Hour))
		if one.creator != "" {
			i["creator"] = one.creator
		}
		if one.meta != nil {
			i["meta"] = one.meta
		}
	}

	missing := func() Response { return Refuse(http.StatusNotFound, 5404, "Image not found") }
	bad := func(why string) Response { return Refuse(http.StatusBadRequest, 5400, "Bad request: "+why) }
	find := func(id string) int {
		return slices.IndexFunc(images, func(i object) bool { return i["id"] == id })
	}
	on := func(pattern string, do func(r *Request, i object) Response) {
		s.Handle(pattern, func(r *Request) Response {
			if at := find(r.PathValue("image")); at >= 0 && r.PathValue("account") == AccountID {
				return do(r, images[at])
			}
			return missing()
		})
	}
	s.Handle("GET /accounts/{account}/images/v2", func(r *Request) Response {
		q := r.URL.Query()
		list := []object{}
		for _, i := range images {
			keep := r.PathValue("account") == AccountID && (!q.Has("creator") || fmt.Sprint(i["creator"]) == q.Get("creator") || q.Get("creator") == "" && i["creator"] == nil)
			for key, want := range q {
				if field, ok := strings.CutPrefix(key, "meta."); ok {
					field, _, _ = strings.Cut(field, "[")
					keep = keep && i["meta"].(object)[field] == want[0]
				}
			}
			if keep {
				list = append(list, shown(i))
			}
		}
		if q.Get("sort_order") == "asc" {
			slices.Reverse(list)
		}
		size, _ := strconv.Atoi(q.Get("per_page"))
		if size <= 0 {
			size = 1000
		}
		start, _ := strconv.Atoi(q.Get("continuation_token"))
		start = min(start, len(list))
		end := min(start+size, len(list))
		var next any
		if end < len(list) {
			next = strconv.Itoa(end)
		}
		return Result(object{"images": list[start:end], "continuation_token": next})
	})
	s.Handle("GET /accounts/{account}/images/v1/stats", func(*Request) Response {
		return Result(object{"count": object{"current": len(images), "allowed": 100000}})
	})
	s.Handle("POST /accounts/{account}/images/v1", func(r *Request) Response {
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
		fields, filename, file := map[string]string{}, "", []byte(nil)
		for {
			part, err := form.NextPart()
			if err != nil {
				break
			}
			data, _ := io.ReadAll(part)
			if part.FormName() == "file" {
				filename, file = part.FileName(), data
			} else {
				fields[part.FormName()] = string(data)
			}
		}
		private := fields["requireSignedURLs"] == "true"
		switch {
		case file == nil && fields["url"] == "":
			return bad("a file or a url is required")
		case file != nil && !strings.HasPrefix(http.DetectContentType(file), "image/") && !bytes.Contains(file, []byte("<svg")):
			return Refuse(http.StatusUnsupportedMediaType, 5455, "Uploaded image must have image/jpeg, image/png, image/webp, image/gif or image/svg+xml content-type")
		case private && fields["id"] != "":
			return bad("private images cannot have a custom id")
		case fields["id"] != "" && find(fields["id"]) >= 0:
			return Refuse(http.StatusConflict, 5409, "Resource already exists")
		}
		if file == nil {
			filename = fields["url"][strings.LastIndex(fields["url"], "/")+1:]
		}
		return Result(shown(add(fields["id"], filename, private, time.Now().UTC())))
	})

	const allVariants, oneVariant = "/accounts/{account}/images/v1/variants", "/accounts/{account}/images/v1/variants/{variant}"
	s.Handle("GET "+allVariants, func(*Request) Response { return Result(object{"variants": variants}) })
	s.Handle("POST "+allVariants, func(r *Request) Response {
		var in object
		r.Decode(&in)
		id, _ := in["id"].(string)
		switch {
		case id == "" || strings.ContainsAny(id, " /-_."):
			return bad("variant ids may only have letters and digits")
		case variants[id] != nil:
			return Refuse(http.StatusConflict, 5409, "Resource already exists")
		}
		variants[id] = in
		return Result(object{"variant": in})
	})
	onVariant := func(method string, do func(r *Request, v object) Response) {
		s.Handle(method+" "+oneVariant, func(r *Request) Response {
			if v := variants[r.PathValue("variant")]; v != nil {
				return do(r, v)
			}
			return Refuse(http.StatusNotFound, 5404, "Variant not found")
		})
	}
	onVariant("GET", func(_ *Request, v object) Response { return Result(object{"variant": v}) })
	onVariant("PATCH", func(r *Request, v object) Response {
		var in object
		r.Decode(&in)
		v["options"], v["neverRequireSignedURLs"] = in["options"], in["neverRequireSignedURLs"]
		return Result(object{"variant": v})
	})
	onVariant("DELETE", func(r *Request, _ object) Response {
		if r.PathValue("variant") == "public" {
			return bad("the public variant cannot be deleted")
		}
		delete(variants, r.PathValue("variant"))
		return Result("")
	})

	const one = "/accounts/{account}/images/v1/{image}"
	on("GET "+one, func(_ *Request, i object) Response { return Result(shown(i)) })
	on("PATCH "+one, func(r *Request, i object) Response {
		var in struct {
			Creator  *string
			Metadata json.RawMessage
			Private  *bool `json:"requireSignedURLs"`
		}
		r.Decode(&in)
		if in.Private != nil && *in.Private != i["requireSignedURLs"] {
			if strings.Contains(i["id"].(string), "/") {
				return bad("private images cannot have a custom id")
			}
			i["requireSignedURLs"], i["id"] = *in.Private, newID()
		}
		if in.Creator != nil {
			i["creator"] = *in.Creator
		}
		if in.Metadata != nil {
			meta := object{}
			_ = json.Unmarshal(in.Metadata, &meta)
			i["meta"] = meta
		}
		return Result(shown(i))
	})
	on("DELETE "+one, func(r *Request, _ object) Response {
		at := find(r.PathValue("image"))
		images = slices.Delete(images, at, at+1)
		return Result(object{})
	})
	// With blob in the pattern neither it nor the one of a variant would be the narrower.
	on("GET "+one+"/{part}", func(r *Request, i object) Response {
		if r.PathValue("part") != "blob" {
			return missing()
		}
		return Raw("image/png", demoPicture(360, 240, i["filename"].(string)))
	})
	s.Handle("GET /open/imagedelivery.net/{path...}", func(r *Request) Response {
		rest, ok := strings.CutPrefix(r.PathValue("path"), imagesHash+"/")
		cut := strings.LastIndex(rest, "/")
		if !ok || cut < 0 {
			return Response{Status: http.StatusNotFound}
		}
		at, v := find(rest[:cut]), variants[rest[cut+1:]]
		switch {
		case at < 0 || v == nil:
			return Response{Status: http.StatusNotFound}
		case images[at]["requireSignedURLs"] == true && v["neverRequireSignedURLs"] != true:
			return Response{Status: http.StatusForbidden}
		}
		return Raw("image/png", demoPicture(360, 240, images[at]["filename"].(string)))
	})
}

// demoPicture is a PNG of a landscape, whose colours and hills are of's own.
func demoPicture(width, height int, of string) []byte {
	seed := 0.0
	for _, r := range of {
		seed = math.Mod(seed*31+float64(r), 997)
	}
	hue := func(shift, light float64) color.RGBA {
		part := func(turn float64) uint8 {
			return uint8(255 * light * (0.68 + 0.32*math.Cos(2*math.Pi*(seed/97+shift+turn))))
		}
		return color.RGBA{part(0), part(0.33), part(0.67), 255}
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	sunX, sunY := 0.2+math.Mod(seed, 61)/100, 0.2+math.Mod(seed, 23)/100
	for y := range height {
		fy := float64(y) / float64(height)
		sky := hue(0, 0.95-0.35*fy)
		for x := range width {
			fx := float64(x) / float64(width)
			c := sky
			if math.Hypot(fx-sunX, (fy-sunY)*float64(height)/float64(width)) < 0.07 {
				c = color.RGBA{255, 244, 214, 255}
			}
			for layer := range 3 {
				l := float64(layer)
				if fy > 0.52+0.15*l+0.07*math.Sin(fx*(4+3*l)+seed+l*2) {
					c = hue(0.12*(l+1), 0.62-0.17*l)
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}
