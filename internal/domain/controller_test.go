package domain

import "testing"

func TestFormatDisplaySTTModel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"voxt-qwen3_asr-00fe8e3ae95c", "Qwen3-ASR"},
		{"VOXT-QWEN3_ASR-00FE8E3AE95C", "Qwen3-ASR"},
		{"voxt-qwen3_asr-1.7b-4bit-00fe8e3ae95c", "Qwen3-ASR 1.7B"},
		{"voxt-qwen3_asr_0.6b_8bit-deadbeef1234", "Qwen3-ASR 0.6B"},
		{"qwen3_asr", "Qwen3-ASR"},
		{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR 1.7B"},
		{"Qwen3-ASR-0.6B-8bit", "Qwen3-ASR 0.6B"},
		{"Apple Speech", "Apple Speech"},
		{"whisper-large-v3-turbo", "whisper-large-v3-turbo"},
		{"voxt-whisper_large_v3_turbo-a1b2c3d4e5f6", "whisper-large-v3-turbo"},
		{"glm-asr", "glm-asr"},
		{"voxt-glm_asr-abcdef123456", "glm-asr"},
		{"paraformer", "paraformer"},
		{"voxt-paraformer-12345678abcd", "paraformer"},
		{"nova-3", "nova-3"},
		{"gpt-4o-mini-transcribe", "gpt-4o-mini-transcribe"},
		{"custom_cloud_model_v2", "custom_cloud_model_v2"},
		{"voxt-00fe8e3ae95c", ""},
	}
	for _, tc := range cases {
		if got := FormatDisplaySTTModel(tc.in); got != tc.want {
			t.Errorf("FormatDisplaySTTModel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatMicDeviceName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"Phone WebRTC Mic", ""},
		{"Phone WebRTC Mic · 鱼@iPhone", "鱼@iPhone"},
		{"Phone WebRTC Mic · iPhone SE (3rd generation)", "iPhone SE"},
		{"iPhone SE (3rd generation)", "iPhone SE"},
		{"iPad Air (5th generation)", "iPad Air"},
		{"iPhone (2nd generation)", "iPhone"},
		{"鱼@iPhone", "鱼@iPhone"},
		{"鱼@iPad", "鱼@iPad"},
		{"OnePlus 7 Pro", "OnePlus 7 Pro"},
		{"MacBook Pro 麦克风", "MacBook Pro 麦克风"},
		{"MacBook Pro Microphone", "MacBook Pro Microphone"},
		{"AirPods Pro", "AirPods Pro"},
		{"Apple Watch", "Apple Watch"},
		{"MacBook Pro (2024)", "MacBook Pro (2024)"},
	}
	for _, tc := range cases {
		if got := FormatMicDeviceName(tc.in); got != tc.want {
			t.Errorf("FormatMicDeviceName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
