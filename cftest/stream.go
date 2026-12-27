package cftest

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, streamData) }

// streamHost is where the account's videos are watched.
const streamHost = "customer-m033z5x00ks6nunl.cloudflarestream.com"

// streamData answers Cloudflare Stream: videos with their captions and downloads, live inputs, and the thumbnails, drawn as asked for. A video that is not ready gets further each time it is asked for.
func streamData(s *Server) {
	type object = map[string]any
	const base = "/accounts/{account}/stream"
	// The newest are in front.
	var videos, inputs []object
	captions, downloads := map[string][]object{}, map[string]object{}

	made := 0
	newID := func() string {
		made++
		return fmt.Sprintf("%08x%08x%08x%08x", 0x6b9e68b0+made*7919, 0x7dfee8cc+made*104729, 0x2d116e4c+made*1299709, 0x51d6a957+made*15485863)
	}
	addresses := func(id string) object {
		return object{"hls": "https://" + streamHost + "/" + id + "/manifest/video.m3u8", "dash": "https://" + streamHost + "/" + id + "/manifest/video.mpd"}
	}
	add := func(name string, seconds float64, at time.Time) object {
		id := newID()
		v := object{"uid": id, "created": at, "uploaded": at, "modified": at, "meta": object{"name": name, "filename": name}, "duration": seconds, "size": int(seconds * 310_000), "input": object{"width": 1920, "height": 1080}, "requireSignedURLs": false, "allowedOrigins": []string{},
			"status": object{"state": "ready", "pctComplete": "100.000000", "errorReasonCode": "", "errorReasonText": ""}, "readyToStream": true, "playback": addresses(id), "preview": "https://" + streamHost + "/" + id + "/watch",
			"thumbnail": "https://" + streamHost + "/" + id + "/thumbnails/thumbnail.jpg", "thumbnailTimestampPct": 0, "creator": nil, "liveInput": nil, "scheduledDeletion": nil, "uploadExpiry": nil, "watermark": nil, "maxSizeBytes": nil, "maxDurationSeconds": nil}
		videos = append([]object{v}, videos...)
		return v
	}
	state := func(v object, state, percent string) {
		v["status"] = object{"state": state, "pctComplete": percent, "errorReasonCode": "", "errorReasonText": ""}
		v["readyToStream"] = state == "ready"
	}
	// begin has v be a file that just came.
	begin := func(v object, as string) object {
		state(v, as, "")
		v["duration"], v["input"] = -1, object{"width": -1, "height": -1}
		return v
	}
	// further has v be a step nearer to being watched.
	further := func(v object) {
		switch v["status"].(object)["state"] {
		case "downloading":
			state(v, "queued", "")
		case "queued":
			state(v, "inprogress", "38.000000")
		case "inprogress":
			state(v, "ready", "100.000000")
			if v["duration"] == -1 {
				v["duration"], v["input"] = 94.4, object{"width": 1280, "height": 720}
			}
		}
	}

	addInput := func(name string, enabled bool, at time.Time) object {
		id := newID()
		secret := func(of int) string {
			return fmt.Sprintf("%024xk%s", 0x5ec3e7a11d+of*made*99991, id)
		}
		i := object{"uid": id, "created": at, "modified": at, "meta": object{"name": name}, "enabled": enabled, "deleteRecordingAfterDays": nil, "preferLowLatency": false, "status": nil,
			"recording":      object{"mode": "automatic", "requireSignedURLs": false, "allowedOrigins": nil, "timeoutSeconds": 0, "hideLiveViewerCount": false},
			"rtmps":          object{"url": "rtmps://live.cloudflare.com:443/live/", "streamKey": secret(1)},
			"srt":            object{"url": "srt://live.cloudflare.com:778", "streamId": id, "passphrase": secret(2)},
			"webRTC":         object{"url": "https://" + streamHost + "/" + secret(3) + "/webRTC/publish"},
			"webRTCPlayback": object{"url": "https://" + streamHost + "/" + id + "/webRTC/play"}, "playback": addresses(id)}
		inputs = append([]object{i}, inputs...)
		return i
	}

	addInput("Rehearsal room", false, demoTime.Add(-90*24*time.Hour))
	studio := addInput("Studio A", true, demoTime.Add(-40*24*time.Hour))
	studio["recording"].(object)["timeoutSeconds"], studio["deleteRecordingAfterDays"] = 30, 90
	studio["status"] = object{"current": object{"state": "connected", "reason": "connected", "ingestProtocol": "rtmp"}, "history": []any{}}

	tour := add("warehouse-tour.mp4", 212, demoTime.Add(-31*24*time.Hour))
	tour["creator"] = "marketing"
	add("Standing desk assembly", 418, demoTime.Add(-20*24*time.Hour))
	training := add("Security training 2026", 3721, demoTime.Add(-12*24*time.Hour))
	training["requireSignedURLs"], training["allowedOrigins"] = true, []string{"learn.example.com"}
	broken := begin(add("holiday-photos.zip", 0, demoTime.Add(-9*24*time.Hour)), "error")
	broken["status"] = object{"state": "error", "step": "encoding", "pctComplete": "", "errorReasonCode": "ERR_NON_VIDEO", "errorReasonText": "The file was not recognized as a valid video file."}
	broken["thumbnail"], broken["size"] = "", 48_200_000
	recorded := add("Studio A 25 Nov 26 09:02 UTC", 5400, demoTime.Add(-6*24*time.Hour))
	recorded["liveInput"] = studio["uid"]
	launch := add("Product launch", 96.5, demoTime.Add(-30*time.Hour))
	launch["meta"].(object)["campaign"] = "winter"
	captions[launch["uid"].(string)] = []object{{"language": "de", "label": "Deutsch", "generated": false, "status": "ready"}, {"language": "en", "label": "English (auto-generated)", "generated": true, "status": "ready"}}
	downloads[launch["uid"].(string)] = object{"default": object{"status": "ready", "percentComplete": 100.0, "url": "https://" + streamHost + "/" + launch["uid"].(string) + "/downloads/default.mp4"}}
	state(add("Customer story, Acme Print", 183, demoTime.Add(-20*time.Minute)), "inprogress", "62.000000")

	missing := func() Response { return Refuse(http.StatusNotFound, 10003, "Not Found") }
	bad := func(why string) Response { return Refuse(http.StatusBadRequest, 10005, "Bad Request: "+why) }
	find := func(list []object, id string) int {
		return slices.IndexFunc(list, func(v object) bool { return v["uid"] == id })
	}
	on := func(pattern string, list *[]object, do func(r *Request, at int, v object) Response) {
		s.Handle(pattern, func(r *Request) Response {
			if at := find(*list, r.PathValue("id")); at >= 0 && r.PathValue("account") == AccountID {
				return do(r, at, (*list)[at])
			}
			return missing()
		})
	}
	file := func(r *Request) (name string, data []byte) {
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
		for {
			part, err := form.NextPart()
			if err != nil {
				return "", nil
			}
			if part.FormName() == "file" {
				data, _ = io.ReadAll(part)
				return part.FileName(), data
			}
		}
	}

	s.Handle("GET "+base, func(r *Request) Response {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		end, _ := time.Parse(time.RFC3339, q.Get("end"))
		list := []object{}
		for _, v := range videos {
			keep := r.PathValue("account") == AccountID && strings.Contains(strings.ToLower(fmt.Sprint(v["meta"].(object)["name"])), strings.ToLower(q.Get("search"))) &&
				(!q.Has("live_input_id") || v["liveInput"] == q.Get("live_input_id")) && (end.IsZero() || v["created"].(time.Time).Before(end))
			if keep && (limit == 0 || len(list) < limit) {
				list = append(list, v)
			}
		}
		return Result(list)
	})
	s.Handle("GET "+base+"/storage-usage", func(*Request) Response {
		seconds := 0.0
		for _, v := range videos {
			if d, ok := v["duration"].(float64); ok {
				seconds += d
			}
		}
		return Result(object{"totalStorageMinutes": seconds / 60, "totalStorageMinutesLimit": 1000, "videoCount": len(videos), "creator": nil})
	})
	s.Handle("POST "+base, func(r *Request) Response {
		name, data := file(r)
		if data == nil {
			return bad("a file is required")
		}
		v := begin(add(name, 0, time.Now().UTC()), "queued")
		v["size"] = len(data)
		return Result(v)
	})
	s.Handle("POST "+base+"/copy", func(r *Request) Response {
		var in struct {
			URL            string
			Meta           object
			Signed         bool     `json:"requireSignedURLs"`
			AllowedOrigins []string `json:"allowedOrigins"`
		}
		r.Decode(&in)
		if in.URL == "" {
			return bad("a url is required")
		}
		v := begin(add(in.URL[strings.LastIndex(in.URL, "/")+1:], 0, time.Now().UTC()), "downloading")
		v["meta"].(object)["downloaded-from"], v["requireSignedURLs"] = in.URL, in.Signed
		for k, one := range in.Meta {
			v["meta"].(object)[k] = one
		}
		return Result(v)
	})
	on("GET "+base+"/{id}", &videos, func(_ *Request, _ int, v object) Response {
		answer := Result(v)
		further(v)
		return answer
	})
	on("POST "+base+"/{id}", &videos, func(r *Request, _ int, v object) Response {
		var in object
		r.Decode(&in)
		for _, field := range []string{"meta", "requireSignedURLs", "allowedOrigins", "creator", "scheduledDeletion", "thumbnailTimestampPct"} {
			if value, ok := in[field]; ok {
				v[field] = value
			}
		}
		return Result(v)
	})
	on("DELETE "+base+"/{id}", &videos, func(_ *Request, at int, _ object) Response {
		videos = slices.Delete(videos, at, at+1)
		return Response{Status: http.StatusOK}
	})
	token := func(_ *Request, _ int, v object) Response {
		return Result(object{"token": "eyJhbGciOiJSUzI1NiIsImtpZCI6ImRlbW8ifQ.eyJzdWIiOiI" + v["uid"].(string)[:12] + "In0.demo-signature"})
	}
	s.Handle("POST "+base+"/{id}/token", func(r *Request) Response {
		for _, list := range [][]object{videos, inputs} {
			if at := find(list, r.PathValue("id")); at >= 0 {
				return token(r, at, list[at])
			}
		}
		return missing()
	})

	captionList := func(id string) Response {
		answer := Result(append([]object{}, captions[id]...))
		for i, c := range captions[id] {
			if c["status"] == "inprogress" {
				captions[id][i] = object{"language": c["language"], "label": c["label"], "generated": true, "status": "ready"}
			}
		}
		return answer
	}
	labels := map[string]string{"en": "English", "de": "Deutsch", "fr": "Français", "ja": "日本語", "es": "Español", "zh-Hans": "简体中文"}
	on("POST "+base+"/{id}/captions/{language}/generate", &videos, func(r *Request, _ int, v object) Response {
		id, language := v["uid"].(string), r.PathValue("language")
		if slices.ContainsFunc(captions[id], func(c object) bool { return c["language"] == language }) {
			return Refuse(http.StatusConflict, 10009, "A caption for this language already exists")
		}
		c := object{"language": language, "label": labels[language] + " (auto-generated)", "generated": true, "status": "inprogress"}
		captions[id] = append(captions[id], c)
		return Result(c)
	})
	on("PUT "+base+"/{id}/captions/{language}", &videos, func(r *Request, _ int, v object) Response {
		id, language := v["uid"].(string), r.PathValue("language")
		if _, data := file(r); !bytes.HasPrefix(data, []byte("WEBVTT")) {
			return bad("the file is not valid WebVTT")
		}
		c := object{"language": language, "label": labels[language], "generated": false, "status": "ready"}
		captions[id] = append(slices.DeleteFunc(captions[id], func(c object) bool { return c["language"] == language }), c)
		return Result(c)
	})
	on("GET "+base+"/{id}/captions/{language}/vtt", &videos, func(*Request, int, object) Response {
		return Raw("text/vtt", []byte("WEBVTT\n\n1\n00:00:00.000 --> 00:00:01.560\nWelcome to the launch.\n"))
	})
	on("DELETE "+base+"/{id}/captions/{language}", &videos, func(r *Request, _ int, v object) Response {
		id := v["uid"].(string)
		captions[id] = slices.DeleteFunc(captions[id], func(c object) bool { return c["language"] == r.PathValue("language") })
		return Result("")
	})

	// "live_inputs" stands where a video's ID does, so the parts of a video cannot have patterns of their own.
	on("GET "+base+"/{id}/{part}", &videos, func(r *Request, _ int, v object) Response {
		id := v["uid"].(string)
		switch r.PathValue("part") {
		case "captions":
			return captionList(id)
		case "downloads":
		default:
			return missing()
		}
		has := downloads[id]
		answer := Result(has)
		for kind, d := range has {
			if d.(object)["status"] == "inprogress" {
				has[kind] = object{"status": "ready", "percentComplete": 100.0, "url": d.(object)["url"]}
			}
		}
		return answer
	})
	on("POST "+base+"/{id}/{part}/{kind}", &videos, func(r *Request, _ int, v object) Response {
		id, kind := v["uid"].(string), r.PathValue("kind")
		end := map[string]string{"default": "mp4", "audio": "m4a"}[kind]
		if end == "" || r.PathValue("part") != "downloads" {
			return bad("unknown download type")
		}
		if downloads[id] == nil {
			downloads[id] = object{}
		}
		downloads[id][kind] = object{"status": "inprogress", "percentComplete": 25.0, "url": "https://" + streamHost + "/" + id + "/downloads/" + kind + "." + end}
		return Result(downloads[id])
	})
	on("DELETE "+base+"/{id}/downloads/{kind}", &videos, func(r *Request, _ int, v object) Response {
		delete(downloads[v["uid"].(string)], r.PathValue("kind"))
		return Result("")
	})

	s.Handle("GET "+base+"/live_inputs", func(r *Request) Response {
		list := []object{}
		for _, i := range inputs {
			if r.PathValue("account") == AccountID {
				list = append(list, object{"uid": i["uid"], "created": i["created"], "modified": i["modified"], "meta": i["meta"], "enabled": i["enabled"], "deleteRecordingAfterDays": i["deleteRecordingAfterDays"]})
			}
		}
		return Result(object{"liveInputs": list, "range": len(list), "total": len(list)})
	})
	change := func(i, in object) Response {
		if days, ok := in["deleteRecordingAfterDays"].(float64); ok && (days < 30 || days > 1096) {
			return bad("deleteRecordingAfterDays must be between 30 and 1096")
		}
		for _, field := range []string{"meta", "enabled", "deleteRecordingAfterDays", "preferLowLatency"} {
			if value, ok := in[field]; ok {
				i[field] = value
			}
		}
		if recording, ok := in["recording"].(object); ok {
			for k, value := range recording {
				i["recording"].(object)[k] = value
			}
		}
		return Result(i)
	}
	s.Handle("POST "+base+"/live_inputs", func(r *Request) Response {
		var in object
		r.Decode(&in)
		i := addInput("", true, time.Now().UTC())
		answer := change(i, in)
		if answer.Status >= http.StatusBadRequest {
			inputs = inputs[1:]
		}
		return answer
	})
	on("GET "+base+"/live_inputs/{id}", &inputs, func(_ *Request, _ int, i object) Response { return Result(i) })
	on("PUT "+base+"/live_inputs/{id}", &inputs, func(r *Request, _ int, i object) Response {
		var in object
		r.Decode(&in)
		return change(i, in)
	})
	on("DELETE "+base+"/live_inputs/{id}", &inputs, func(_ *Request, at int, _ object) Response {
		inputs = slices.Delete(inputs, at, at+1)
		return Response{Status: http.StatusOK}
	})
	on("POST "+base+"/live_inputs/{id}/rotate_keys", &inputs, func(_ *Request, _ int, i object) Response {
		made++
		key := func(of int) string { return fmt.Sprintf("%024xk%s", 0x7e3c0a55d1+of*made*77773, i["uid"]) }
		i["rtmps"].(object)["streamKey"], i["srt"].(object)["passphrase"] = key(1), key(2)
		i["webRTC"], i["keysRotatedAt"] = object{"url": "https://" + streamHost + "/" + key(3) + "/webRTC/publish"}, time.Now().UTC()
		return Result(i)
	})

	s.Handle("GET /open/"+streamHost+"/{id}/thumbnails/thumbnail.jpg", func(r *Request) Response {
		at := find(videos, r.PathValue("id"))
		switch {
		case at < 0:
			return Response{Status: http.StatusNotFound}
		case videos[at]["requireSignedURLs"] == true:
			return Response{Status: http.StatusUnauthorized}
		}
		return Raw("image/png", demoPicture(320, 180, fmt.Sprint(videos[at]["meta"].(object)["name"])))
	})
}
