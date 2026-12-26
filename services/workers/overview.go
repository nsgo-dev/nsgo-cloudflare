package workers

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// overview is the script's numbers, what takes its traffic and what it runs with.
func (s *scriptPage) overview(cx *core.Scope) core.Node {
	bindings, runtime := newBindingPart(s, cx), newRuntimeForm(s, cx)
	observability, sampling := s.observability(cx)
	forwarding, tails := s.forwarding(cx)
	traffic := newDeployForm(s, cx)
	return core.Group{
		kit.Scroll(
			s.figures, s.figures.outcomes(cx),
			ui.FormSection{Title: locales.ActiveDeployment(cx), TestID: "active", Children: []core.Node{
				kit.Async[chunk[Deployment]]{Resource: s.deployments.first, IsEmpty: func(c chunk[Deployment]) bool { return len(c.items) == 0 },
					Empty: ui.FormRow{Title: locales.NotDeployed(cx)}, Then: s.active, Style: core.Style{MinHeight: core.Pt(80)}}.Render(cx),
				// Its dialog keeps the names it opened with, and has only parts of their IDs before the versions are in.
				core.Show{When: func() bool {
					_, known := s.versions.first.Get()
					return s.deployments.first.Err() == nil && len(s.current().Shares) > 1 && (known || s.versions.first.Err() != nil)
				}, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.ChangeTraffic(cx), Variant: ui.FormRowAccent, OnPress: traffic.split, TestID: "change-traffic"}
				}},
			}},
			runtime.section(cx),
			observability, forwarding,
			// The settings' failure shows once, above.
			core.Show{When: func() bool { _, ok := s.settings.Get(); return ok && s.settings.Err() == nil }, Then: bindings.section},
		),
		traffic.dialog(cx), runtime.dialog(cx), bindings.dialogs(cx),
		sampling, tails,
	}
}

// bindingRows lists bindings by type, then name. show opens one, as an ID or a JSON text seldom fits its row.
func bindingRows(cx *core.Scope, all []Binding, show func(Binding)) core.Node {
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(a, b Binding) int { return strings.Compare(typeName(cx, a.Type), typeName(cx, b.Type)) })
	rows := make(core.Group, len(all))
	for i, b := range all {
		row := ui.FormRow{Title: b.Name, TitleMaxLines: 1, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, Detail: typeName(cx, b.Type), TestID: "binding-" + b.Name}
		if b.Target != "" {
			row.Value = func() string { return b.Target }
		}
		if show != nil {
			row.OnPress = func() { show(b) }
			row = kit.Row(row)
		}
		rows[i] = row
	}
	return rows
}

// typeName is a binding's type in words, or the API's own for one this package does not know.
func typeName(cx *core.Scope, typ string) string {
	switch typ {
	case "kv_namespace":
		return locales.TypeKv(cx)
	case "d1":
		return locales.TypeD1(cx)
	case "r2_bucket":
		return locales.TypeR2(cx)
	case "queue":
		return locales.TypeQueue(cx)
	case "service":
		return locales.TypeService(cx)
	case "durable_object_namespace":
		return locales.TypeDurableObject(cx)
	case "workflow":
		return locales.TypeWorkflow(cx)
	case "ai":
		return locales.TypeAi(cx)
	case "vectorize":
		return locales.TypeVectorize(cx)
	case "hyperdrive":
		return locales.TypeHyperdrive(cx)
	case "analytics_engine":
		return locales.TypeAnalytics(cx)
	case "browser":
		return locales.TypeBrowser(cx)
	case "images":
		return locales.TypeImages(cx)
	case "assets":
		return locales.TypeAssets(cx)
	case "send_email":
		return locales.TypeEmail(cx)
	case "mtls_certificate":
		return locales.TypeCertificate(cx)
	case "plain_text", "text_blob":
		return locales.TypeText(cx)
	case "json":
		return locales.TypeJson(cx)
	case "secret_text", "secrets_store_secret":
		return locales.TypeSecret(cx)
	case "secret_key":
		return locales.TypeKey(cx)
	case "wasm_module":
		return locales.TypeWasm(cx)
	case "version_metadata":
		return locales.TypeVersion(cx)
	case "ai_search":
		return locales.TypeAiSearch(cx)
	case "ai_search_namespace":
		return locales.TypeAiSearchNamespace(cx)
	case "artifacts":
		return locales.TypeArtifacts(cx)
	case "dispatch_namespace":
		return locales.TypeDispatch(cx)
	case "federated_credential":
		return locales.TypeCredential(cx)
	case "flagship":
		return locales.TypeFlagship(cx)
	case "k2":
		return locales.TypeK2(cx)
	case "media":
		return locales.TypeMedia(cx)
	case "messaging":
		return locales.TypeMessaging(cx)
	case "oidc_token":
		return locales.TypeToken(cx)
	case "pipelines":
		return locales.TypePipeline(cx)
	case "ratelimit":
		return locales.TypeRateLimit(cx)
	case "vpc_network":
		return locales.TypeVpcNetwork(cx)
	case "vpc_service":
		return locales.TypeVpcService(cx)
	case "worker_loader":
		return locales.TypeLoader(cx)
	case "data_blob":
		return locales.TypeData(cx)
	}
	return typ
}

// active is the versions that take the traffic, and who put them there.
func (s *scriptPage) active(cx *core.Scope, get func() chunk[Deployment]) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d := get().items[0]
		rows := core.Group{}
		for _, share := range d.Shares {
			rows = append(rows, ui.FormRow{TitleFunc: func() string { return s.versionName(share.VersionID) }, DetailFunc: func() string { return s.versionMessage(share.VersionID) },
				Value: func() string { return percent(cx, share.Percentage) }})
		}
		rows = append(rows, ui.FormRow{Title: locales.Deployed(cx), Value: func() string { return kit.Time(cx, d.Created) }})
		if d.Author != "" {
			rows = append(rows, ui.FormRow{Title: locales.Author(cx), Value: func() string { return d.Author }})
		}
		return rows
	})
}

// versionName is what people call a version: its number where the list of versions has it, else the start of its ID.
func (s *scriptPage) versionName(id string) string {
	for _, v := range s.versions.items() {
		if v.ID == id {
			return locales.VersionNumber(s.cx, strconv.Itoa(v.Number))
		}
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (s *scriptPage) versionMessage(id string) string {
	for _, v := range s.versions.items() {
		if v.ID == id {
			return v.Message
		}
	}
	return ""
}

func percent(cx *core.Scope, n float64) string {
	return i18n.FormatNumberWith(cx.Env().Language(), n/100, i18n.NumberOptions{Percent: true, MaxFraction: 2})
}

func (s *scriptPage) runtime(cx *core.Scope, get func() Settings) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		v := get()
		rows := core.Group{}
		for _, row := range [][2]string{{locales.CompatibilityDate(cx), v.CompatibilityDate}, {locales.CompatibilityFlags(cx), strings.Join(v.CompatibilityFlags, ", ")},
			{locales.UsageModel(cx), s.usageModel(v.UsageModel)}, {locales.Placement(cx), placementName(cx, v.Placement)}, {locales.CpuLimit(cx), limitText(cx, v.CPULimit)}} {
			if row[1] != "" {
				rows = append(rows, ui.FormRow{Title: row[0], Value: func() string { return row[1] }})
			}
		}
		if len(rows) == 0 {
			return ui.FormRow{Title: locales.CompatibilityDate(cx), Value: func() string { return "—" }}
		}
		return rows
	})
}

// limitText is a limit of CPU time, empty for none.
func limitText(cx *core.Scope, d time.Duration) string {
	if d == 0 {
		return ""
	}
	return i18n.FormatUnit(cx.Env().Language(), float64(d.Milliseconds()), "millisecond", i18n.ShortWidth)
}

func placementName(cx *core.Scope, mode string) string {
	if mode == "smart" {
		return locales.Smart(cx)
	}
	return mode
}
