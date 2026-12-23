package search

import (
	"testing"

	"github.com/hybridgroup/yzma/pkg/llama"
)

func TestTheCPUStartsNoGPU(t *testing.T) {
	mp := llama.ModelParams{SplitMode: llama.SplitModeLayer}
	if place(&mp, CPU); mp.SplitMode != llama.SplitModeNone || mp.MainGpu != -1 {
		t.Errorf("split %d, main GPU %d: llama.cpp would start a GPU", mp.SplitMode, mp.MainGpu)
	}
}
