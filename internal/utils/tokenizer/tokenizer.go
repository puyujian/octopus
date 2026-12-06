package tokenizer

import (
	"sync"

	"github.com/tiktoken-go/tokenizer/codec"
)

var o200kCodecPool = sync.Pool{
	New: func() any {
		return codec.NewO200kBase()
	},
}

func CountTokens(content, model string) int {
	if content == "" {
		return 0
	}
	// TODO 更多模型
	enc := o200kCodecPool.Get().(*codec.Codec)
	defer o200kCodecPool.Put(enc)
	tc, err := enc.Count(content)
	if err != nil {
		return 0
	}
	return tc
}
