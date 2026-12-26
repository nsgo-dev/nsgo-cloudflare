package cftest

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

func init() { services = append(services, workersAIData) }

// aiModel is a model of the fake catalogue with what it takes, as a JSON Schema.
type aiModel struct {
	name, task, description, created string
	properties                       map[string]any
	input                            string
}

// The schemas are Cloudflare's own, cut down to the fields.
const (
	aiChatSchema = `{"type":"object","oneOf":[{"properties":{"prompt":{"type":"string"},"max_tokens":{"type":"integer","default":256},"temperature":{"type":"number","default":0.6,"minimum":0,"maximum":5}}},
{"properties":{"messages":{"type":"array"},"stream":{"type":"boolean","default":false},"max_tokens":{"type":"integer","default":256},"temperature":{"type":"number","default":0.6,"minimum":0,"maximum":5}}}]}`
	aiOpenAISchema = `{"anyOf":[{"type":"object","properties":{"messages":{"type":"array"},"stream":{"type":"boolean","default":false},"max_tokens":{"type":["integer","null"]},"temperature":{"type":"number","default":1,"minimum":0,"maximum":2}}}]}`
	aiTextSchema   = `{"type":"object","oneOf":[{"properties":{"text":{"oneOf":[{"type":"string"},{"type":"array"}]}}}]}`
)

func aiPrice(in, out float64) []map[string]any {
	prices := []map[string]any{{"unit": "per M input tokens", "price": in, "currency": "USD"}}
	if out > 0 {
		prices = append(prices, map[string]any{"unit": "per M output tokens", "price": out, "currency": "USD"})
	}
	return prices
}

var aiModels = []aiModel{
	{"@cf/openai/gpt-oss-120b", "Text Generation", "OpenAI’s open-weight models designed for powerful reasoning, agentic tasks, and versatile developer use cases – gpt-oss-120b is for production, general purpose, high reasoning use-cases.", "2025-08-05 10:27:29.131",
		map[string]any{"context_window": "128000", "price": aiPrice(0.35, 0.75), "function_calling": "true", "reasoning": "true", "async_queue": "true"}, aiOpenAISchema},
	{"@cf/meta/llama-3.3-70b-instruct-fp8-fast", "Text Generation", "Llama 3.3 70B quantized to fp8 precision, optimized to be faster.", "2024-12-06 17:09:18.338",
		map[string]any{"context_window": "24000", "price": aiPrice(0.293, 2.253), "function_calling": "true", "async_queue": "true", "terms": "https://github.com/meta-llama/llama-models/blob/main/models/llama3_3/LICENSE"}, aiChatSchema},
	{"@cf/meta/llama-3.2-11b-vision-instruct", "Text Generation", "The Llama 3.2-Vision instruction-tuned models are optimized for visual recognition, image reasoning, captioning, and answering general questions about an image.", "2024-09-25 05:36:04.547",
		map[string]any{"context_window": "128000", "price": aiPrice(0.0485, 0.676), "vision": "true", "lora": "true"}, aiChatSchema},
	{"@cf/cloudflare/clef", "Text Generation", "Clef is a 27B multimodal decision model that turns a state and a schema of typed questions into decisions. It reads the state as text, JSON, images, or video, and returns a probability for every allowed option of every question.", "2026-09-29 14:05:24.552",
		map[string]any{"context_window": "65536", "price": aiPrice(0.24, 0), "vision": "true", "info": "https://huggingface.co/Cloudflare/clef"}, `{"type":"object","properties":{"state":{},"questions":{"type":"object"},"instructions":{"type":"string"}},"required":["state","questions"]}`},
	{"@cf/black-forest-labs/flux-1-schnell", "Text-to-Image", "FLUX.1 [schnell] is a 12 billion parameter rectified flow transformer capable of generating images from text descriptions. ", "2024-08-29 16:37:39.541",
		map[string]any{"terms": "https://bfl.ai/legal/terms-of-service"}, `{"type":"object","properties":{"prompt":{"type":"string"},"steps":{"type":"integer","maximum":8}},"required":["prompt"],"additionalProperties":false}`},
	{"@cf/black-forest-labs/flux-2-klein-9b", "Text-to-Image", "FLUX.2 [klein] 9B is an ultra-fast, distilled image model with enhanced quality.", "2026-01-15 16:14:27.113",
		map[string]any{"partner": "true"}, `{"type":"object","properties":{"multipart":{"type":"object","properties":{"body":{"type":"object"},"contentType":{"type":"string"}}}},"required":["multipart"]}`},
	{"@cf/leonardo/phoenix-1.0", "Text-to-Image", "Phoenix 1.0 is a model by Leonardo.Ai that generates images with exceptional prompt adherence and coherent text.", "2025-08-25 18:12:18.073",
		map[string]any{"partner": "true", "price": []map[string]any{{"unit": "per 512 by 512 tile", "price": 0.00583, "currency": "USD"}, {"unit": "per step", "price": 0.00011, "currency": "USD"}}},
		`{"type":"object","properties":{"prompt":{"type":"string"},"negative_prompt":{"type":"string"},"num_steps":{"type":"integer","default":25,"maximum":50},"seed":{"type":"integer"},"width":{"type":"integer","default":1024,"maximum":2048},"height":{"type":"integer","default":1024,"maximum":2048}},"required":["prompt"]}`},
	{"@cf/baai/bge-m3", "Text Embeddings", "Multi-Functionality, Multi-Linguality, and Multi-Granularity embeddings model.", "2024-05-22 19:27:09.781",
		map[string]any{"context_window": "60000", "price": aiPrice(0.0118, 0)}, aiTextSchema},
	{"@cf/google/embeddinggemma-2", "Multimodal Embeddings", "EmbeddingGemma 2 is a 300M parameter model that embeds text, images and audio into one space.", "2026-11-04 10:00:00.000",
		map[string]any{"output_dimensions": "768"}, `{"oneOf":[{"type":"object","properties":{"input":{"anyOf":[{"type":"string"},{"type":"array"}]},"dimensions":{"type":"integer","default":768}}}]}`},
	{"@cf/meta/m2m100-1.2b", "Translation", "Multilingual encoder-decoder (seq-to-seq) model trained for Many-to-Many multilingual translation", "2023-09-25 19:21:11.898",
		map[string]any{"price": aiPrice(0.342, 0.342), "async_queue": "true", "languages": "english, chinese, french, spanish, arabic, russian, german, japanese, portuguese, hindi", "info": "https://github.com/facebookresearch/fairseq/tree/main/examples/m2m_100"},
		`{"type":"object","oneOf":[{"properties":{"text":{"type":"string"},"source_lang":{"type":"string","default":"en"},"target_lang":{"type":"string"}},"required":["text","target_lang"]}]}`},
	{"@cf/ai4bharat/indictrans2-en-indic-1B", "Translation", "IndicTrans2 is the first open-source transformer-based multilingual NMT model that supports high-quality translations across all the 22 scheduled Indic languages", "2025-09-23 00:00:00.000",
		map[string]any{"price": aiPrice(0.342, 0.342)}, `{"type":"object","properties":{"text":{"oneOf":[{"type":"string"},{"type":"array"}]},"target_language":{"type":"string","enum":["ben_Beng","hin_Deva","tam_Taml","urd_Arab"],"default":"hin_Deva"}},"required":["text","target_language"]}`},
	{"@cf/huggingface/distilbert-sst-2-int8", "Text Classification", "Distilled BERT model that was finetuned on SST-2 for sentiment classification", "2023-09-25 19:21:11.898",
		map[string]any{"price": aiPrice(0.0263, 0)}, `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`},
	{"@cf/baai/bge-reranker-base", "Text Classification", "Different from embedding model, reranker uses question and document as input and directly output similarity instead of embedding.", "2025-02-14 12:28:19.009",
		map[string]any{"price": aiPrice(0.0031, 0)}, `{"type":"object","properties":{"query":{"type":"string"},"top_k":{"type":"integer"},"contexts":{"type":"array"}},"required":["query","contexts"]}`},
	{"@cf/openai/whisper-large-v3-turbo", "Automatic Speech Recognition", "Whisper is a pre-trained model for automatic speech recognition (ASR) and speech translation. ", "2024-05-22 00:02:18.656",
		map[string]any{"price": []map[string]any{{"unit": "per audio minute", "price": 0.000513, "currency": "USD"}}, "async_queue": "true"}, `{"type":"object","properties":{"audio":{"anyOf":[{"type":"string"},{"type":"object"}]},"language":{"type":"string"},"task":{"type":"string","default":"transcribe"}},"required":["audio"]}`},
	{"@cf/deepgram/nova-3", "Automatic Speech Recognition", "Transcribe audio using Deepgram’s speech-to-text model", "2025-06-05 16:05:15.199",
		map[string]any{"price": []map[string]any{{"unit": "per audio minute", "price": 0.0052, "currency": "USD"}}, "partner": "true", "realtime": "true"}, `{"type":"object","properties":{"audio":{"type":"object","properties":{"body":{"type":"object"},"contentType":{"type":"string"}}},"detect_language":{"type":"boolean"},"language":{"type":"string"}},"required":["audio"]}`},
	{"@cf/deepgram/flux", "Automatic Speech Recognition", "Flux is the first conversational speech recognition model built specifically for voice agents.", "2025-09-29 21:07:55.114",
		map[string]any{"price": []map[string]any{{"unit": "per audio minute (websocket)", "price": 0.0077, "currency": "USD"}}, "partner": "true", "realtime": "true"}, `{"type":"object","properties":{"encoding":{"type":"string"},"sample_rate":{"type":"string"}}}`},
	{"@cf/deepgram/aura-2-en", "Text-to-Speech", "Aura-2 is a context-aware text-to-speech (TTS) model that applies natural pacing, expressiveness, and fillers based on the context of the provided text.", "2025-10-09 22:19:34.483",
		map[string]any{"price": []map[string]any{{"unit": "per 1k characters", "price": 0.03, "currency": "USD"}}, "partner": "true", "realtime": "true"}, `{"type":"object","properties":{"text":{"type":"string"},"speaker":{"type":"string","enum":["andromeda","apollo","arcas","aries","asteria","athena","atlas","aurora","draco","harmonia","helena","hermes","iris","juno","luna","orion","thalia","zeus"],"default":"luna"}},"required":["text"]}`},
	{"@cf/moondream/moondream3.1-9B-A2B", "Image-to-Text", "Moondream 3.1 is a vision language model that answers questions about an image, captions it, and finds objects in it.", "2026-07-08 13:20:41.310",
		map[string]any{"context_window": "32768", "price": aiPrice(0.3, 1), "vision": "true", "reasoning": "true"}, `{"type":"object","properties":{"task":{"type":"string","enum":["query","caption","point","detect"],"default":"query"},"image":{"type":"string"},"question":{"type":"string","default":"What's in this image?"},"target":{"type":"string","default":"person"},"stream":{"type":"boolean","default":false}}}`},
	{"@cf/microsoft/resnet-50", "Image Classification", "50 layers deep image classification CNN trained on more than 1M images from ImageNet", "2023-09-25 19:21:11.898",
		map[string]any{"price": []map[string]any{{"unit": "per inference request", "price": 0.00000251, "currency": "USD"}}}, `{"oneOf":[{"type":"string","format":"binary"},{"type":"object","properties":{"image":{"type":"array"}},"required":["image"]}]}`},
	{"@cf/facebook/bart-large-cnn", "Summarization", "BART is a transformer encoder-encoder (seq2seq) model with a bidirectional (BERT-like) encoder and an autoregressive (GPT-like) decoder. You can use this model for text summarization.", "2023-11-27 18:25:35.359",
		map[string]any{}, `{"type":"object","properties":{"input_text":{"type":"string"},"max_length":{"type":"integer","default":1024}},"required":["input_text"]}`},
}

// aiAnswer is what every chat model of the fake says.
const aiAnswer = "Workers run **close to the reader**, so the first byte leaves within a few milliseconds.\n\n" +
	"| Step | Time |\n|---|---|\n| TLS handshake | 9 ms |\n| Worker | 3 ms |\n\n" +
	"```js\nexport default {\n  fetch: () => new Response(\"Hello\"),\n};\n```\n"

// aiSeen is what every model of the fake sees in a picture.
const aiSeen = "Sand dunes at dusk under a low, pale sun. The ridges lie in three layers, the nearest one the darkest."

// workersAIData answers the model catalogue and runs of its models.
func workersAIData(s *Server) {
	var list []map[string]any
	for _, m := range aiModels {
		properties := []map[string]any{}
		for _, id := range slices.Sorted(maps.Keys(m.properties)) {
			properties = append(properties, map[string]any{"property_id": id, "value": m.properties[id]})
		}
		list = append(list, map[string]any{"id": s.ID(), "source": 1, "name": m.name, "description": m.description, "created_at": m.created, "tags": []string{}, "deprecated": false,
			"task": map[string]any{"id": s.ID(), "name": m.task, "description": ""}, "properties": properties})
	}
	find := func(name string) *aiModel {
		if i := slices.IndexFunc(aiModels, func(m aiModel) bool { return m.name == name }); i >= 0 {
			return &aiModels[i]
		}
		return nil
	}
	missing := Refuse(http.StatusBadRequest, 5007, "No such model")

	s.Handle("GET /accounts/{account}/ai/models/search", func(r *Request) Response { return Page(r, list) })
	s.Handle("GET /accounts/{account}/ai/models/schema", func(r *Request) Response {
		m := find(r.URL.Query().Get("model"))
		if m == nil {
			return missing
		}
		return Result(map[string]any{"input": json.RawMessage(m.input), "output": map[string]any{}})
	})
	s.Handle("POST /accounts/{account}/ai/run/{model...}", func(r *Request) Response {
		m := find(r.PathValue("model"))
		if m == nil {
			return Refuse(http.StatusBadRequest, 7000, "No route for that URI")
		}
		return m.run(r)
	})
}

// run answers as m's task does.
func (m *aiModel) run(r *Request) Response {
	in := map[string]any{}
	if m.task == "Image Classification" {
		if len(r.Body) == 0 {
			return Refuse(http.StatusBadRequest, 5006, "Error: required properties at '/' are 'image'")
		}
		return Result([]map[string]any{{"label": "SANDBAR", "score": 0.6127}, {"label": "SEASHORE", "score": 0.1894}, {"label": "VALLEY", "score": 0.0712}, {"label": "VOLCANO", "score": 0.0381}, {"label": "LAKESIDE", "score": 0.0204}})
	}
	r.Decode(&in)
	bad := func(field string) Response {
		return Refuse(http.StatusBadRequest, 5006, "Error: required properties at '/' are '"+field+"'")
	}
	text := func(name string) string { t, _ := in[name].(string); return t }
	whole := func(name string) int { n, _ := in[name].(float64); return int(n) }
	switch m.task {
	case "Text Generation":
		if in["messages"] == nil {
			return bad("messages")
		}
		answer := aiAnswer
		if messages, _ := in["messages"].([]any); len(messages) > 0 {
			if last, _ := messages[len(messages)-1].(map[string]any); aiPictured(last["content"]) {
				answer = aiSeen
			}
		}
		return m.chat(answer, in["stream"] == true, whole("max_tokens"))
	case "Text-to-Speech":
		if text("text") == "" {
			return bad("text")
		}
		return Raw("audio/wav", aiSpeech())
	case "Image-to-Text":
		metrics := map[string]any{"input_tokens": 742, "output_tokens": 28}
		if text("image") == "" && text("task") != "query" {
			return bad("image")
		}
		switch text("task") {
		case "caption":
			return Result(map[string]any{"caption": aiSeen, "finish_reason": "stop", "metrics": metrics})
		case "detect":
			return Result(map[string]any{"objects": []map[string]any{{"x_min": 0.59, "y_min": 0.27, "x_max": 0.77, "y_max": 0.57}}, "metrics": metrics})
		case "point":
			return Result(map[string]any{"points": []map[string]any{{"x": 0.68, "y": 0.42}}, "metrics": metrics})
		}
		return Result(map[string]any{"answer": aiSeen, "reasoning": map[string]any{"text": "The light is low and the sky is still blue, so it is dusk."}, "finish_reason": "stop", "metrics": metrics})
	case "Text-to-Image":
		width, height, prompt := whole("width"), whole("height"), text("prompt")
		if strings.Contains(m.name, "flux-2") {
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || params["boundary"] == "" {
				return Refuse(http.StatusBadRequest, 5006, "Error: required properties at '/' are 'multipart'")
			}
			form, err := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"]).ReadForm(1 << 20)
			if err != nil {
				return bad("prompt")
			}
			field := func(name string) string { return strings.Join(form.Value[name], "") }
			prompt = field("prompt")
			width, _ = strconv.Atoi(field("width"))
			height, _ = strconv.Atoi(field("height"))
		}
		if prompt == "" {
			return bad("prompt")
		}
		if width == 0 {
			width = 1024
		}
		if height == 0 {
			height = 1024
		}
		picture := aiPicture(width/4, height/4)
		if strings.Contains(m.name, "phoenix") {
			return Raw("image/png", picture)
		}
		return Result(map[string]any{"image": base64.StdEncoding.EncodeToString(picture)})
	case "Text Embeddings":
		if in["text"] == nil {
			return bad("text")
		}
		texts, many := in["text"].([]any)
		if !many {
			texts = []any{in["text"]}
		}
		data := make([][]float64, len(texts))
		for i, t := range texts {
			data[i] = aiVector(fmt.Sprint(t), 1024)
		}
		return Result(map[string]any{"shape": []int{len(texts), 1024}, "data": data, "pooling": "cls"})
	case "Multimodal Embeddings":
		return Result(map[string]any{"object": "list", "model": m.name, "data": []map[string]any{{"object": "embedding", "index": 0, "embedding": aiVector(text("input"), 768)}}})
	case "Translation":
		if text("target_language") != "" {
			return Result(map[string]any{"translations": []string{"[" + text("target_language") + "] " + text("text")}})
		}
		if text("target_lang") == "" {
			return bad("target_lang")
		}
		return Result(map[string]any{"translated_text": "[" + text("target_lang") + "] " + text("text")})
	case "Text Classification":
		if contexts, ok := in["contexts"].([]any); ok {
			answer := []map[string]any{}
			for i := range contexts {
				answer = append(answer, map[string]any{"id": len(contexts) - 1 - i, "score": 0.93 / float64(1+4*i)})
			}
			return Result(map[string]any{"response": answer})
		}
		return Result([]map[string]any{{"label": "NEGATIVE", "score": 0.0021}, {"label": "POSITIVE", "score": 0.9979}})
	case "Summarization":
		words := strings.Fields(text("input_text"))
		return Result(map[string]any{"summary": strings.Join(words[:min(len(words), 12)], " ") + "…"})
	case "Automatic Speech Recognition":
		const said = "Welcome back. Today we look at how a request finds the nearest data centre."
		if strings.Contains(m.name, "nova") {
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "audio/") {
				return bad("audio")
			}
			return Result(map[string]any{"results": map[string]any{"channels": []map[string]any{{"alternatives": []map[string]any{{"transcript": said, "confidence": 0.99}}}}}})
		}
		if text("audio") == "" {
			return bad("audio")
		}
		return Result(map[string]any{"text": " " + said, "word_count": 14, "vtt": "WEBVTT\n\n00:00.000 --> 00:04.200\n" + said + "\n", "transcription_info": map[string]any{"language": "en", "duration": 4.2}})
	}
	return Refuse(http.StatusBadRequest, 5006, "Error: this model takes another input")
}

// aiPictured reports whether a message's content has a picture among its parts.
func aiPictured(content any) bool {
	parts, _ := content.([]any)
	return slices.ContainsFunc(parts, func(p any) bool { part, _ := p.(map[string]any); return part["type"] == "image_url" })
}

// chat gives answer in the form m streams in: OpenAI's for the models that came from there, Cloudflare's own for the others.
func (m *aiModel) chat(answer string, stream bool, limit int) Response {
	openAI := strings.Contains(m.name, "gpt-oss")
	usage := map[string]any{"prompt_tokens": 24, "completion_tokens": 96, "total_tokens": 120}
	if limit > 0 && limit < 96 {
		usage["completion_tokens"], usage["total_tokens"] = limit, 24+limit
	}
	const thought = "The user asks about latency. I should name the two steps that matter and show a minimal Worker."
	if !stream {
		if openAI {
			return Result(map[string]any{"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": answer, "reasoning_content": thought}}}, "usage": usage})
		}
		return Result(map[string]any{"response": answer, "usage": usage})
	}
	var b bytes.Buffer
	send := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Fprintf(&b, "data: %s\n\n", data)
	}
	delta := func(d map[string]any, finish any) {
		send(map[string]any{"object": "chat.completion.chunk", "model": m.name, "choices": []map[string]any{{"index": 0, "delta": d, "finish_reason": finish}}})
	}
	if openAI {
		for _, w := range strings.SplitAfter(thought, " ") {
			delta(map[string]any{"reasoning_content": w}, nil)
		}
	}
	for _, w := range strings.SplitAfter(answer, " ") {
		if openAI {
			delta(map[string]any{"content": w}, nil)
		} else {
			send(map[string]any{"response": w, "p": "abdefgh"})
		}
	}
	if openAI {
		delta(map[string]any{}, "stop")
		send(map[string]any{"choices": []any{}, "usage": usage})
	} else {
		send(map[string]any{"response": "", "usage": usage})
	}
	b.WriteString("data: [DONE]\n\n")
	return Raw("text/event-stream", b.Bytes())
}

// aiVector is a vector of n values that depends on text alone.
func aiVector(text string, n int) []float64 {
	seed := 0.0
	for _, r := range text {
		seed += float64(r)
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = math.Round(math.Sin(seed+float64(i)*1.7)*1e6) / 1e8
	}
	return out
}

// aiPicture is a PNG of dunes at dusk.
func aiPicture(width, height int) []byte {
	width, height = min(max(width, 16), 512), min(max(height, 16), 512)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			fx, fy := float64(x)/float64(width), float64(y)/float64(height)
			c := color.RGBA{uint8(40 + 190*fy), uint8(50 + 90*fy), uint8(120 - 20*fy), 255}
			if math.Hypot(fx-0.68, (fy-0.42)*float64(height)/float64(width)) < 0.09 {
				c = color.RGBA{255, 226, 170, 255}
			}
			for layer, base := range []float64{0.58, 0.7, 0.84} {
				if fy > base+0.05*math.Sin(fx*(5+3*float64(layer))+float64(layer)*2) {
					shade := float64(3-layer) / 3
					c = color.RGBA{uint8(60 + 130*shade), uint8(35 + 60*shade), uint8(50 + 30*shade), 255}
				}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// aiSpeech is three soft notes as a WAV file.
func aiSpeech() []byte {
	const rate, seconds = 8000, 3
	var b bytes.Buffer
	size := uint32(rate * seconds * 2)
	b.WriteString("RIFF")
	write := func(values ...any) {
		for _, v := range values {
			_ = binary.Write(&b, binary.LittleEndian, v)
		}
	}
	write(36 + size)
	b.WriteString("WAVEfmt ")
	write(uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate*2), uint16(2), uint16(16))
	b.WriteString("data")
	write(size)
	notes := []float64{392, 440, 523.25}
	for i := range rate * seconds {
		t := float64(i%rate) / rate
		write(int16(6000 * math.Sin(2*math.Pi*notes[i/rate]*t) * math.Sin(math.Pi*t)))
	}
	return b.Bytes()
}
