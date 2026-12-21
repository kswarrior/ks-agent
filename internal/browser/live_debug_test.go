package browser

import (
	"context"
	"encoding/json"
	"ks-agent/internal/config"
	"testing"
	"time"
)

func TestDebugLiveBingDom(t *testing.T) {
	cfgDir := t.TempDir()
	m := New(&config.Config{ConfigDir: cfgDir, BrowserProfileDir: cfgDir + "/profile", BrowserHeadless: true, BrowserIdleTimeout: 300, BrowserDownloadRoot: cfgDir + "/dl"})
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := m.ExecuteTool(ctx, "browser_navigate", map[string]any{"url": "https://www.bing.com/search?q=golang+official+documentation&setlang=en-us&cc=us"}, ToolOptions{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	expr := `JSON.stringify({
	  url: location.href, title: document.title,
	  bResults: !!document.querySelector('#b_results'),
	  liCount: document.querySelectorAll('#b_results > li').length,
	  algoCount: document.querySelectorAll('li.b_algo').length,
	  h2aCount: document.querySelectorAll('#b_results h2 a[href]').length,
	  mainCount: document.querySelectorAll('main').length,
	  bodyStart: (document.body.innerText||'').slice(0, 600),
	  liHtml: (document.querySelector('#b_results > li')||{}).outerHTML ? document.querySelector('#b_results > li').outerHTML.slice(0, 1200) : '',
	  classes: Array.from(document.querySelectorAll('#b_results > li')).slice(0,5).map(x=>x.className)
	})`
	res, err := m.ExecuteTool(ctx, "browser_evaluate", map[string]any{"expression": expr}, ToolOptions{})
	if err != nil {
		t.Fatalf("eval: %v", err)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	t.Logf("dom: %s", b)
}
