package gemini

// Placement: backend/codec/gemini/r350ha_thought_media_note_test.go
// Package: gemini
//
// R350 W32 Lane A：gemini 响应解码里，媒体 part 与 thought:true / functionCall
// 同体时落进思考/函数调用分支，inlineData/fileData 被静默跳过——既不投递也不
// 报 droppedResponseMediaNote。text+媒体同体的同款缺口早已补齐（见 decodeParts
// 与 DecodeResponseLossy 的 text 分支注释），thought/functionCall 两条分支漏了。
// 客户端只看到文字/调用，分不清「模型没画」与「画了被我们丢了」。
// 以下钉住：这两条分支上的媒体与纯媒体 part 同款报出；对照组钉住纯媒体仍报、
// 纯思考文本不误报。

import "testing"

const r350haPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

const r350haMediaNote = "dropped a image/png part from the response"

// 流式：thought:true + inlineData 同 part → 媒体丢弃必须报出。
func TestR350HAThoughtMediaPartNotedStreaming(t *testing.T) {
	dec := newStreamDecoder()
	_, err := dec.Feed("", `{"candidates":[{"index":0,"content":{"parts":[`+
		`{"thought":true,"text":"considering the image","inlineData":{"mimeType":"image/png","data":"`+r350haPNG+`"}}`+
		`]},"finishReason":"STOP"}]}`)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	dec.Finish()
	if !anyNoteContains(dec.Notes(), r350haMediaNote) {
		t.Errorf("thought+媒体同 part 的媒体丢弃没被报出：%v", dec.Notes())
	}
}

// 非流式：thought:true + inlineData 同 part → 同款报出（流式/非流式同损同报）。
func TestR350HAThoughtMediaPartNotedNonStream(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[` +
		`{"thought":true,"text":"considering the image","inlineData":{"mimeType":"image/png","data":"` + r350haPNG + `"}}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !anyNoteContains(notes, r350haMediaNote) {
		t.Errorf("非流式 thought+媒体同 part 的媒体丢弃没被报出：%v", notes)
	}
}

// 流式：functionCall + inlineData 同 part → 调用照常投递，媒体丢弃仍须报出。
func TestR350HAFunctionCallMediaPartNotedStreaming(t *testing.T) {
	dec := newStreamDecoder()
	_, err := dec.Feed("", `{"candidates":[{"index":0,"content":{"parts":[`+
		`{"functionCall":{"name":"render_image","args":{}},"inlineData":{"mimeType":"image/png","data":"`+r350haPNG+`"}}`+
		`]},"finishReason":"STOP"}]}`)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	dec.Finish()
	if !anyNoteContains(dec.Notes(), r350haMediaNote) {
		t.Errorf("functionCall+媒体同 part 的媒体丢弃没被报出：%v", dec.Notes())
	}
}

// 非流式：functionCall + inlineData 同 part → 同款报出。
func TestR350HAFunctionCallMediaPartNotedNonStream(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[` +
		`{"functionCall":{"name":"render_image","args":{}},"inlineData":{"mimeType":"image/png","data":"` + r350haPNG + `"}}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !anyNoteContains(notes, r350haMediaNote) {
		t.Errorf("非流式 functionCall+媒体同 part 的媒体丢弃没被报出：%v", notes)
	}
}

// 对照：纯媒体 part（无 thought/functionCall）既有注记不受影响。
func TestR350HAPlainMediaPartStillNoted(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[` +
		`{"inlineData":{"mimeType":"image/png","data":"` + r350haPNG + `"}}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if !anyNoteContains(notes, r350haMediaNote) {
		t.Errorf("纯媒体 part 的既有注记丢了：%v", notes)
	}
}

// 对照：纯思考文本（无媒体）不误报媒体丢弃。
func TestR350HAThoughtTextOnlyNoMediaNote(t *testing.T) {
	body := []byte(`{"candidates":[{"index":0,"content":{"parts":[` +
		`{"thought":true,"text":"just thinking"}` +
		`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1}}`)
	_, notes, err := DecodeResponseLossy(body)
	if err != nil {
		t.Fatalf("DecodeResponseLossy: %v", err)
	}
	if anyNoteContains(notes, "part from the response") {
		t.Errorf("纯思考文本被误报为媒体丢弃：%v", notes)
	}
}
