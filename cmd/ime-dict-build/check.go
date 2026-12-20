package main

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	"github.com/ybbapp/mypeless/internal/imepack"
)

func checkModern(files map[string][]byte, d imepack.Decoder) error {
	var err error
	d.English, err = imepack.ParseEnglish(files["base-en.pack"])
	if err != nil {
		return err
	}
	fmt.Printf("zh=%d en=%d\n", len(d.Base.Words), len(d.English.Words))
	if len(d.Base.Words) < 250000 || len(d.Base.Words) > 320000 || len(d.English.Words) < 69000 {
		return fmt.Errorf("unexpected dictionary size")
	}
	for _, term := range strings.Fields("GitHub Docker Kubernetes OpenAI ChatGPT LLM CUDA iPhone") {
		got := d.CompleteEnglish(strings.ToLower(term), 1)
		if len(got) != 1 || got[0].Text != term {
			return fmt.Errorf("English lookup %s: %v", term, got)
		}
	}
	if b := files["assoc-zh.pack"]; b != nil {
		d.Assoc, err = imepack.ParseAssoc(b)
		if err != nil {
			return err
		}
		fmt.Println("edges", binary.LittleEndian.Uint32(b[16:]))
		for _, src := range []string{"今天", "微信", "手机"} {
			links := d.Next(src, 5)
			fmt.Println(src, links)
			for _, target := range reviewed[src] {
				if !slices.ContainsFunc(links, func(e imepack.Edge) bool { return e.Target == target }) {
					return fmt.Errorf("missing %s -> %s", src, target)
				}
			}
		}
	}
	check := func(key, want string) error {
		got := d.Decode(key, "", 5)
		for i, c := range got {
			if c.Text == want && c.Consumed == len(key) {
				fmt.Printf("%s → %s #%d\n", key, want, i+1)
				return nil
			}
		}
		return fmt.Errorf("%s missing %s: %v", key, want, got)
	}
	for _, term := range strings.Fields("CoWoS HBM EUV FinFET GAA MOSFET PCB BGA LoRA RAG MoE GitHub Docker Kubernetes OpenAI ChatGPT LLM CUDA iPhone") {
		if err = check(strings.ToLower(term), term); err != nil {
			return err
		}
	}
	for _, item := range [][2]string{
		{"kvcache", "KV Cache"},
		{"liupian", "流片"},
		{"guangkejiao", "光刻胶"},
		{"shike", "蚀刻"},
		{"xianjinfengzhuang", "先进封装"},
		{"dayuyanmoxing", "大语言模型"},
		{"laquqingqiu", "拉取请求"},
		{"weixin", "微信"},
		{"douyin", "抖音"},
		{"xiaohongshu", "小红书"},
		{"suanli", "算力"},
		{"aimoxing", "AI模型"},
		{"yongdocker", "用Docker"},
		{"gith", "GitHub"},
		{"githbu", "GitHub"},
	} {
		if err = check(item[0], item[1]); err != nil {
			return err
		}
	}
	for _, id := range []string{"tech-ai-dev", "tech-semi-ee"} {
		if err = d.AddDomain(files["pack-"+id+".pack"]); err != nil {
			return err
		}
	}
	if err = check("dizhishipei", "低秩适配"); err != nil {
		return err
	}
	return check("quoudianrong", "去耦电容")
}
