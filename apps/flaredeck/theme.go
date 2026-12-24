package main

import "github.com/nsgo-dev/nsgo/core"

// theme is DESIGN.md's look: ink on a near-white canvas, or the reverse, with hairlines for edges and blue, amber and red only for what they mean.
func theme() *core.Theme {
	t := core.DefaultTheme()
	t.Radius = 6
	ink, paper := core.RGB(0x171717), core.RGB(0xededed)
	t.Light = core.Palette{
		Background: core.RGB(0xffffff), Surface: core.RGB(0xffffff), SurfaceHover: ink.Faded(0.05), SurfacePressed: ink.Faded(0.09),
		Border: core.RGB(0xebebeb), Text: ink, TextMuted: core.RGB(0x666666),
		Accent: ink, AccentHover: core.RGB(0x383838), AccentPressed: core.RGB(0x000000), AccentText: core.RGB(0xffffff),
		Danger: core.RGB(0xc50000), Warning: core.RGB(0xab570a), Success: core.RGB(0x1a7f45),
		Selection: core.RGBA(0x0070f3, 0.2), Focus: core.RGBA(0x0070f3, 0.7), Scrollbar: ink.Faded(0.3),
		Colors: map[string]core.Color{
			"inset": core.RGB(0xfafafa), "raised": core.RGB(0xffffff), "field": core.RGB(0xffffff), "fieldBorder": core.RGB(0xdddddd),
			"line": core.RGB(0xebebeb), "faint": core.RGB(0x737373), "accentFill": ink, "light": ink, "onLight": core.RGB(0xffffff),
			"track": ink.Faded(0.2), "knob": core.RGB(0xffffff), "code": core.RGB(0x333333), "info": core.RGB(0x0761d1), "down": core.RGB(0xc50000),
		},
	}
	t.Dark = core.Palette{
		Background: core.RGB(0x0a0a0a), Surface: core.RGB(0x171717), SurfaceHover: paper.Faded(0.07), SurfacePressed: paper.Faded(0.12),
		Border: core.RGB(0x2e2e2e), Text: paper, TextMuted: core.RGB(0xa1a1a1),
		Accent: paper, AccentHover: core.RGB(0xffffff), AccentPressed: core.RGB(0xcccccc), AccentText: core.RGB(0x0a0a0a),
		Danger: core.RGB(0xff6166), Warning: core.RGB(0xf5a623), Success: core.RGB(0x62c073),
		Selection: core.RGBA(0x52a8ff, 0.3), Focus: core.RGBA(0x52a8ff, 0.8), Scrollbar: paper.Faded(0.35),
		Colors: map[string]core.Color{
			"inset": core.RGB(0x111111), "raised": core.RGB(0x1f1f1f), "field": core.RGB(0x0f0f0f), "fieldBorder": core.RGB(0x3a3a3a),
			"line": core.RGB(0x242424), "faint": core.RGB(0x8a8a8a), "accentFill": paper, "light": paper, "onLight": core.RGB(0x0a0a0a),
			"track": paper.Faded(0.25), "knob": core.RGB(0xffffff), "code": core.RGB(0xd4d4d4), "info": core.RGB(0x52a8ff), "down": core.RGB(0xff6166),
		},
	}
	return t
}
