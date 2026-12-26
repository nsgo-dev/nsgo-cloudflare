package workersai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/chat"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai/locales"
)

// maxPicture bounds a picture that goes to a model, whose request is a third longer than the file.
const maxPicture = 20 << 20

// pictureTypes are the formats every platform shows and Go measures.
var pictureTypes = []string{"image/png", "image/jpeg"}

func (p *playground) choosePictures(several bool, then func([]Picture)) {
	p.cx.PickFiles(core.PickFilesOptions{Types: pictureTypes, TypesName: locales.Pictures(p.cx), Multiple: several}, func(files []core.File, err error) {
		if err != nil {
			kit.Fail(p.cx, err)
		}
		if len(files) > 0 {
			p.readPictures(files, then)
		}
	})
}

// dropPictures takes the files at uris, dropped on the composer.
func (p *playground) dropPictures(uris []string, then func([]Picture)) {
	var files []core.File
	for _, uri := range uris {
		file, err := core.FileFromURL(uri)
		if err != nil {
			kit.Fail(p.cx, err)
			return
		}
		files = append(files, file)
	}
	if len(files) > 0 {
		p.readPictures(files, then)
	}
}

// readPictures hands then the files' pictures, or says which of them is none.
func (p *playground) readPictures(files []core.File, then func([]Picture)) {
	tooLarge, wrong := errors.New(locales.TooLarge(p.cx, kit.Bytes(p.cx, maxPicture))), errors.New(locales.NotPicture(p.cx))
	pictures := make([]Picture, len(files))
	p.reading.Run(func(context.Context) error {
		for i, file := range files {
			data, err := readFile(file, maxPicture)
			if err != nil {
				return err
			}
			if len(data) > maxPicture {
				return tooLarge
			}
			if pictures[i] = pictureOf(data); !slices.Contains(pictureTypes, pictures[i].ContentType) || pictures[i].Width == 0 {
				return wrong
			}
			pictures[i] = upright(pictures[i])
		}
		return nil
	}, func() { then(pictures) })
}

// readFile is what file holds, or a byte more than most of it, and deletes the copy a phone made.
func readFile(file core.File, most int64) ([]byte, error) {
	if file.Temporary {
		defer func() { _ = os.Remove(file.Path) }()
	}
	f, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, most+1))
}

// attach puts pictures beside the draft, in place of the one there when the model looks at one at a time.
func (p *playground) attach(use Use) func([]Picture) {
	return func(pictures []Picture) {
		if use == UseChat {
			pictures = append(slices.Clone(p.pictures.GetUntracked()), pictures...)
		}
		p.pictures.Set(pictures[max(len(pictures)-p.mostPictures(use), 0):])
	}
}

// mostPictures is how many go with one message.
func (p *playground) mostPictures(use Use) int {
	if use == UseChat {
		return 8
	}
	return 1
}

// attached are the pictures beside the draft, to be taken away again.
func (p *playground) attached(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		pictures := p.pictures.Get()
		nodes := make([]core.Node, len(pictures))
		for i, picture := range pictures {
			nodes[i] = chat.AttachmentPreview{Label: locales.PictureNumber(cx, i+1), RemoveLabel: locales.RemovePicture(cx, i+1), Image: core.ImageSource{Data: picture.Data},
				OnRemove: func() { p.pictures.Set(slices.Delete(slices.Clone(pictures), i, i+1)) }}
		}
		return core.HStack(core.Style{Gap: 8, Wrap: core.Wrap}, nodes...)
	})
}

// asked is what a run was asked, with its pictures over the words.
func asked(cx *core.Scope, r *run) core.Node {
	text := core.Text{Content: r.prompt, Selectable: core.SelectableOn, Style: ui.TypeBody}
	if len(r.pictures) == 0 {
		return text
	}
	nodes := make([]core.Node, len(r.pictures))
	for i, picture := range r.pictures {
		nodes[i] = ui.Image{Source: core.ImageSource{Data: picture.Data}, Label: locales.PictureNumber(cx, i+1), ResizeMode: core.Cover, TestID: "asked-picture", Style: core.Style{Width: core.Pt(96), Height: core.Pt(96)}}
	}
	row := core.HStack(core.Style{Gap: 8, Wrap: core.Wrap}, nodes...)
	if r.prompt == "" {
		return row
	}
	return core.VStack(core.Style{Gap: 8}, row, text)
}

// lookName is a task in a few letters.
func lookName(cx *core.Scope, task LookTask) string {
	switch task {
	case LookDescribe:
		return locales.LookDescribe(cx)
	case LookFind:
		return locales.LookFind(cx)
	case LookPoint:
		return locales.LookPoint(cx)
	}
	return locales.LookAsk(cx)
}

// lookTasks picks what the model does with the picture.
func (p *playground) lookTasks(cx *core.Scope) core.Node {
	var options []ui.Option[LookTask]
	for _, task := range []LookTask{LookAsk, LookDescribe, LookFind, LookPoint} {
		options = append(options, ui.Option[LookTask]{Value: task, Label: lookName(cx, task)})
	}
	return ui.Select[LookTask]{Options: options, Value: p.look.Get, OnChange: p.look.Set, Label: locales.Task(cx), TestID: "look-task",
		Style: core.Style{Height: core.Pt(26), Width: core.Pt(130), FlexShrink: core.Shrink(1), MinWidth: core.Pt(84)}}
}

// lookHint says what the text beside the picture is for.
func (p *playground) lookHint(cx *core.Scope) string {
	switch p.look.Get() {
	case LookDescribe:
		return locales.NoText(cx)
	case LookFind, LookPoint:
		return locales.WhatToFind(cx)
	}
	return locales.Question(cx)
}

// lookReady reports whether there is what the task needs: a picture, and a text for all but a description.
func (p *playground) lookReady() bool {
	return len(p.pictures.Get()) > 0 && (p.look.Get() == LookDescribe || strings.TrimSpace(p.draft.Get()) != "")
}

// lookAt is a request to look at picture.
func (p *playground) lookAt(r LookRequest) func(ctx context.Context, run *run) error {
	c, model := p.client, p.model.Name
	return func(ctx context.Context, run *run) error {
		look, err := c.Look(ctx, model, r)
		if err != nil {
			return err
		}
		p.cx.Post(func() {
			run.usage.Set(look.Usage)
			run.reasoning.Set(look.Reasoning)
			run.text.Set(look.Text)
			if r.Task == LookFind || r.Task == LookPoint {
				run.answer.Set(&answer{picture: &r.Picture, look: &look})
			}
		})
		return nil
	}
}

// marked is the picture of a with what was found in it.
func marked(cx *core.Scope, r *run, a *answer) core.Node {
	line := core.Style{Position: core.Absolute, BorderColor: core.ColorAccent}
	at := func(v float64) core.Length { return core.Pct(float32(v * 100)) }
	nodes := []core.Node{ui.Image{Source: core.ImageSource{Data: a.picture.Data}, Label: r.prompt, ResizeMode: core.Contain, AspectRatio: a.picture.ratio(), TestID: "picture", Style: core.Style{Width: core.Pct(100)}}}
	for _, b := range a.look.Boxes {
		box := line
		box.Left, box.Top, box.Width, box.Height, box.BorderWidth, box.CornerRadius = at(b.Left), at(b.Top), at(b.Right-b.Left), at(b.Bottom-b.Top), 2, 3
		nodes = append(nodes, core.View{Style: box, TestID: "found"})
	}
	for _, d := range a.look.Points {
		dot := line
		dot.Left, dot.Top, dot.Width, dot.Height, dot.BorderWidth, dot.CornerRadius = at(d.X), at(d.Y), core.Pt(12), core.Pt(12), 2, 6
		// The middle of it is the point.
		dot.Margin, dot.Background = core.Edges{Top: -6, Left: -6}, ui.Alpha(core.ColorAccent, 0.35)
		nodes = append(nodes, core.View{Style: dot, TestID: "found"})
	}
	return core.VStack(core.Style{Width: core.Pct(100), MaxWidth: core.Pt(pictureSide * core.Points(min(a.picture.ratio(), 1)))}, nodes...)
}

// found is how many places a look marked.
func (l *Look) found() int { return len(l.Boxes) + len(l.Points) }

// lookText is what was found as JSON, in fractions of the picture.
func lookText(l *Look) string {
	places := []any{}
	for _, b := range l.Boxes {
		places = append(places, map[string]float64{"x_min": b.Left, "y_min": b.Top, "x_max": b.Right, "y_max": b.Bottom})
	}
	for _, d := range l.Points {
		places = append(places, map[string]float64{"x": d.X, "y": d.Y})
	}
	data, _ := json.Marshal(places)
	return string(data)
}

// pictureButton opens a file dialog from within the composer.
func (p *playground) pictureButton(use Use) func(cx *core.Scope) core.Node {
	return func(cx *core.Scope) core.Node {
		return chat.IconAction{Label: locales.AddPicture(cx), Icon: lucide.ImagePlus, Disabled: p.reading.Busy, OnPress: func() { p.choosePictures(use == UseChat, p.attach(use)) }, TestID: "add-picture"}
	}
}
