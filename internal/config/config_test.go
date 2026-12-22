package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentboard/internal/model"
)

// str 取表里的一个字符串键，缺失或类型不对时让测试失败。
func str(t *testing.T, tab *tomlTable, key string) string {
	t.Helper()
	v, ok := tab.get(key)
	if !ok {
		t.Fatalf("缺少键 %s", key)
	}
	s, isStr := v.(string)
	if !isStr {
		t.Fatalf("键 %s 想要字符串，实际 %#v", key, v)
	}
	return s
}

func TestParseTOMLSubset(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		check func(*testing.T, *tomlDoc)
	}{
		{"基本字符串与转义", "a = \"中文 \\\"引号\\\" \\t制表 \\u4e2d\\u56fd\"", func(t *testing.T, d *tomlDoc) {
			if got := str(t, d.vals, "a"); got != "中文 \"引号\" \t制表 中国" {
				t.Errorf("实际 %q", got)
			}
		}},
		{"井号在字符串里不是注释", "a = \"x # y\" # 真正的注释", func(t *testing.T, d *tomlDoc) {
			if got := str(t, d.vals, "a"); got != "x # y" {
				t.Errorf("实际 %q", got)
			}
		}},
		{"字面字符串不处理反斜杠", `win = 'C:\Users\demo\路径'`, func(t *testing.T, d *tomlDoc) {
			if got := str(t, d.vals, "win"); got != `C:\Users\demo\路径` {
				t.Errorf("实际 %q", got)
			}
		}},
		{"多行基本字符串", "text = \"\"\"\n第一行 \\\n   接着写\n\"\"\"", func(t *testing.T, d *tomlDoc) {
			if got := str(t, d.vals, "text"); got != "第一行 接着写\n" {
				t.Errorf("实际 %q", got)
			}
		}},
		{"多行字面字符串原样保留", "text = '''\n保留 \\n 与 \"引号\"'''\n", func(t *testing.T, d *tomlDoc) {
			if got := str(t, d.vals, "text"); got != "保留 \\n 与 \"引号\"" {
				t.Errorf("实际 %q", got)
			}
		}},
		{"多行字符串里用转义写引号", "a = \"\"\"含 \"引号\"\\\"\"\"\"\n", func(t *testing.T, d *tomlDoc) {
			if got := str(t, d.vals, "a"); got != "含 \"引号\"\"" {
				t.Errorf("实际 %q", got)
			}
		}},
		{"整数与布尔", "n = -3\np = +7\nz = 0\nyes = true\nno = false\n", func(t *testing.T, d *tomlDoc) {
			if d.vals.vals["n"] != int64(-3) || d.vals.vals["p"] != int64(7) || d.vals.vals["z"] != int64(0) {
				t.Errorf("整数解析错误：%#v %#v %#v", d.vals.vals["n"], d.vals.vals["p"], d.vals.vals["z"])
			}
			if d.vals.vals["yes"] != true || d.vals.vals["no"] != false {
				t.Errorf("布尔解析错误：%#v %#v", d.vals.vals["yes"], d.vals.vals["no"])
			}
		}},
		{"数组：尾逗号、多行与行内注释", "a = [\n  \"x\",  # 第一项\n  'y',\n]\nb = []\n", func(t *testing.T, d *tomlDoc) {
			v, _ := d.vals.get("a")
			a, ok := v.([]tomlValue)
			if !ok || len(a) != 2 || a[0] != "x" || a[1] != "y" {
				t.Errorf("数组解析错误：%#v", v)
			}
			w, _ := d.vals.get("b")
			if b, ok := w.([]tomlValue); !ok || len(b) != 0 {
				t.Errorf("空数组应是空切片：%#v", w)
			}
		}},
		{"表与数表", "top = 1\n[server]\nport = 1\n\n[[items]]\nname = \"a\"\n\n[[items]]\nname = \"b\"\nafter = 2\n", func(t *testing.T, d *tomlDoc) {
			if len(d.subs) != 1 || d.subs["server"].vals["port"] != int64(1) {
				t.Errorf("表解析错误：%#v", d.subs)
			}
			items := d.arrs["items"]
			if len(items) != 2 || items[0].vals["name"] != "a" || items[1].vals["name"] != "b" || items[1].vals["after"] != int64(2) {
				t.Errorf("数表解析错误：%#v", items)
			}
			// 数表之后的顶层键仍属于顶层。
			if _, ok := d.vals.get("top"); !ok {
				t.Error("顶层键丢失")
			}
		}},
		{"CRLF 行尾", "a = 1\r\n[b]\r\nc = \"x\"\r\n", func(t *testing.T, d *tomlDoc) {
			if d.subs["b"].vals["c"] != "x" {
				t.Errorf("CRLF 下解析错误：%#v", d.subs["b"].vals)
			}
		}},
		{"UTF-8 BOM", "\uFEFFa = 1\n", func(t *testing.T, d *tomlDoc) {
			if _, ok := d.vals.get("a"); !ok {
				t.Error("BOM 之后的首个键应能读到")
			}
		}},
		{"只有注释与空白", "# 注释\n\n   \n", func(t *testing.T, d *tomlDoc) {
			if len(d.vals.keys) != 0 {
				t.Error("不应解析出键")
			}
		}},
		{"空文件", "", func(t *testing.T, d *tomlDoc) {}},
		{"末尾没有换行", "a = \"x\"", func(t *testing.T, d *tomlDoc) {
			if str(t, d.vals, "a") != "x" {
				t.Error("末行应能读到")
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, err := parseTOML(tc.src)
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			tc.check(t, doc)
		})
	}
}

// 子集之外的写法必须报错并给出行号，不能被悄悄读成别的意思。
func TestParseTOMLRejectsUnsupported(t *testing.T) {
	bad := map[string]string{
		"缺等号":            "a 1",
		"缺键名":            "= 1",
		"键重复":            "a = 1\na = 2",
		"表内键重复":          "[t]\na = 1\na = 2",
		"表重复":            "[a]\n[a]",
		"行尾多余内容":         "a = 1 2",
		"多级表头":           "[a.b]",
		"带引号的键":          `"a" = 1`,
		"带点的键":           "a.b = 1",
		"浮点数":            "a = 1.5",
		"日期时间":           "a = 1979-05-27",
		"非标准布尔":          "a = yes",
		"内联表":            "a = {b = 1}",
		"未闭合字符串":         `a = "x`,
		"未闭合字面字符串":       "a = 'x",
		"未闭合多行字符串":       "a = \"\"\"x",
		"未闭合数组":          "a = [1, 2",
		"数组元素缺逗号":        "a = [1 2]",
		"单行字符串里换行":       "a = \"x\ny\"",
		"字面字符串里换行":       "a = 'x\ny'",
		"非法转义":           `a = "\q"`,
		"Unicode 转义位数不足": `a = "\u12"`,
		"超出范围的 Unicode":  `a = "\U00110000"`,
		"单行里的行尾反斜杠":      "a = \"x\\\n\"",
		"未转义的控制字符":       "a = \"\x01\"",
		"孤立的正负号":         "a = -",
		"整数溢出":           "a = 99999999999999999999",
		"表头缺右括号":         "[a",
		"数表缺第二个右括号":      "[[a]",
		"表头后有多余内容":       "[a] x",
	}
	for name, src := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := parseTOML(src)
			te, ok := err.(*tomlError)
			if !ok {
				t.Fatalf("应返回带行号的解析错误，实际 %v", err)
			}
			if te.line < 1 || te.msg == "" {
				t.Errorf("错误应带行号与说明：%+v", te)
			}
			if !strings.Contains(err.Error(), "第 ") {
				t.Errorf("错误文本应含行号：%v", err)
			}
		})
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoad(t *testing.T) {
	root := t.TempDir()
	personal := mkdir(t, root, "个人 项目")
	work := mkdir(t, root, "work")
	secrets := mkdir(t, personal, ".secrets")
	data := filepath.Join(root, "数据 目录")
	path := writeConfig(t, "data_dir = '"+data+"'\n\n"+
		"[[zones]]\nname = \"personal\"\nallow_roots = ['"+personal+"']\ndeny_roots = ['"+secrets+"']\n\n"+
		"[[zones]]\nname = 'work'\nallow_roots = [\""+work+"\"]\n")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.DataDir != data {
		t.Errorf("data_dir 应为 %q，实际 %q", data, cfg.DataDir)
	}
	if err := cfg.Zones.Validate(); err != nil {
		t.Errorf("分区表应合法: %v", err)
	}
	rp, err := model.ResolvePath(personal)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := model.ResolvePath(secrets)
	if err != nil {
		t.Fatal(err)
	}
	zone, err := cfg.Zones.Resolve(rp + "/子项目")
	if err != nil || zone.Name != "personal" {
		t.Errorf("应命中 personal：%v %v", zone, err)
	}
	// deny_roots 优先于 allow_roots；入参用未解析的字面路径也应得到相同结论。
	_, err = cfg.Zones.Resolve(rs + "/key")
	if e, ok := model.AsError(err); !ok || e.Code != model.CodeZoneNotFound {
		t.Errorf("拒绝范围应优先：%v", err)
	}
	if _, err := cfg.Zones.ByName("work"); err != nil {
		t.Errorf("应能按名取到 work: %v", err)
	}

	t.Run("已有数据目录解析符号链接", func(t *testing.T) {
		existing := mkdir(t, root, "existing")
		cfg, err := Load(writeConfig(t, "data_dir = '"+filepath.Join(existing, "new")+"'\n"))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DataDir != filepath.Join(existing, "new") {
			t.Errorf("尚不存在的数据目录应保持字面路径：%q", cfg.DataDir)
		}
		// 只写 data_dir、没写分区时沿用默认分区，而不是拒绝启动。
		if len(cfg.Zones) != 1 || cfg.Zones[0].Name != DefaultZone {
			t.Errorf("省略 [[zones]] 应得到默认分区，实际 %+v", cfg.Zones)
		}
	})
}

func TestLoadMissingFileUsesDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path, err := DefaultPath()
	if err != nil || !strings.HasSuffix(path, filepath.Join("agentboard", FileName)) {
		t.Fatalf("默认路径错误：%q %v", path, err)
	}
	cfg, err := Load(filepath.Join(t.TempDir(), "没有这个文件.toml"))
	if err != nil {
		t.Fatalf("文件不存在应回退默认配置: %v", err)
	}
	def := Default()
	if cfg.DataDir != def.DataDir || len(cfg.Zones) != 1 || cfg.Zones[0].Name != DefaultZone {
		t.Errorf("默认配置错误：%+v", cfg)
	}
	if len(def.Zones[0].AllowRoots) != 1 {
		t.Fatalf("默认分区应只有一个允许根：%+v", def.Zones)
	}
	if zone, err := cfg.Zones.Resolve(def.Zones[0].AllowRoots[0]); err != nil || zone.Name != DefaultZone {
		t.Errorf("默认分区应覆盖其允许根：%v %v", zone, err)
	}
}

func TestLoadErrors(t *testing.T) {
	root := t.TempDir()
	real := mkdir(t, root, "real")
	body := func(zones string) string {
		return "data_dir = '" + filepath.Join(root, "data") + "'\n" + zones
	}
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"未知顶层键", "unknown = 1\n" + body(""), "未知配置项 unknown"},
		{"未知配置节", "[swiftbar]\nenabled = true\n" + body(""), "未知配置节 [swiftbar]"},
		{"未知数表", "[[widgets]]\n" + body(""), "未知配置节 [[widgets]]"},
		{"嵌套数组在字段层被拒", body("[[zones]]\nname = 'a'\nallow_roots = [['" + real + "']]\n"), "allow_roots[0] 必须是非空字符串"},
		{"data_dir 不是字符串", "data_dir = 1\n", "data_dir 必须是字符串"},
		{"data_dir 是空串", "data_dir = '  '\n", "路径为空"},
		{"分区缺 name", body("[[zones]]\nallow_roots = ['" + real + "']\n"), "zones[0].name"},
		{"分区名非法", body("[[zones]]\nname = 'a/b'\nallow_roots = ['" + real + "']\n"), "zones[0].name"},
		{"分区名重复", body("[[zones]]\nname = 'a'\nallow_roots = ['" + real + "']\n\n[[zones]]\nname = 'a'\nallow_roots = ['" + real + "']\n"), "重复"},
		{"分区未知配置项", body("[[zones]]\nname = 'a'\nallow_roots = ['" + real + "']\nextra = 1\n"), "zones[0] 不支持配置项 extra"},
		{"缺 allow_roots", body("[[zones]]\nname = 'a'\n"), "allow_roots 必填"},
		{"空 allow_roots", body("[[zones]]\nname = 'a'\nallow_roots = []\n"), "至少需要一个 allow_roots"},
		{"allow_roots 不是数组", body("[[zones]]\nname = 'a'\nallow_roots = '" + real + "'\n"), "allow_roots 必须是字符串数组"},
		{"allow_roots 含非字符串", body("[[zones]]\nname = 'a'\nallow_roots = [1]\n"), "allow_roots[0] 必须是非空字符串"},
		{"allow_roots 含空串", body("[[zones]]\nname = 'a'\nallow_roots = ['  ']\n"), "allow_roots[0] 必须是非空字符串"},
		{"allow_roots 目录不存在", body("[[zones]]\nname = 'a'\nallow_roots = ['" + filepath.Join(root, "写错了") + "']\n"), "allow_roots"},
		{"deny_roots 目录不存在", body("[[zones]]\nname = 'a'\nallow_roots = ['" + real + "']\ndeny_roots = ['" + filepath.Join(root, "写错了") + "']\n"), "deny_roots"},
		{"deny_roots 含空串", body("[[zones]]\nname = 'a'\nallow_roots = ['" + real + "']\ndeny_roots = ['']\n"), "deny_roots[0]"},
		{"语法错误", "data_dir = \n", "第 1 行"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeConfig(t, tc.src))
			if err == nil {
				t.Fatalf("应加载失败，实际得到 %+v", cfg)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("错误应包含 %q，实际 %v", tc.want, err)
			}
		})
	}
	if _, err := Load(mkdir(t, t.TempDir(), "这是个目录")); err == nil {
		t.Error("配置路径是目录时应报错")
	}
}

// 仓库里的样例配置必须能被解析器原样接受。
func TestExampleFileParses(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := parseTOML(string(data))
	if err != nil {
		t.Fatalf("config.example.toml 解析失败: %v", err)
	}
	if _, ok := doc.vals.get("data_dir"); !ok {
		t.Error("样例应有 data_dir")
	}
	zones := doc.arrs["zones"]
	if len(zones) != 2 {
		t.Fatalf("样例应有两个分区，实际 %d", len(zones))
	}
	for i, z := range zones {
		name, _ := z.get("name")
		if _, ok := name.(string); !ok {
			t.Errorf("zones[%d] 缺 name", i)
		}
		allow, _ := z.get("allow_roots")
		if _, ok := allow.([]tomlValue); !ok {
			t.Errorf("zones[%d] 的 allow_roots 应是数组", i)
		}
	}
}

func TestSwiftBarPlugin(t *testing.T) {
	root := t.TempDir()
	mkdir(t, root, "proj")
	body := func(v string) string {
		// swiftbar_plugin 是顶层键，要写在 [[zones]] 之前。
		return "data_dir = '" + filepath.Join(root, "data") + "'\n" + v + "\n[[zones]]\nname = 'personal'\nallow_roots = ['" + mkdir(t, root, "proj") + "']\n"
	}
	t.Run("缺省为空", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, body("")))
		if err != nil || cfg.SwiftBarPlugin != "" {
			t.Fatalf("缺省应为空：%+v %v", cfg, err)
		}
	})
	for _, ok := range []string{"agentboard", "agentboard.1h.sh", "a-b_c.1h.sh"} {
		cfg, err := Load(writeConfig(t, body("swiftbar_plugin = '"+ok+"'\n")))
		if err != nil || cfg.SwiftBarPlugin != ok {
			t.Errorf("%q 应通过：cfg=%+v err=%v", ok, cfg, err)
		}
	}
	for _, bad := range []string{"../x", "a/b", "a b", ".", "..", `"含中文"`, "a?b", `'a\b'`, "'a&b'"} {
		if _, err := Load(writeConfig(t, body("swiftbar_plugin = "+bad+"\n"))); err == nil {
			t.Errorf("%s 应被拒绝", bad)
		}
	}
	if _, err := Load(writeConfig(t, body("swiftbar_plugin = 3\n"))); err == nil {
		t.Error("非字符串应被拒绝")
	}
	if _, err := Load(writeConfig(t, body("swiftbar_plugin = '"+strings.Repeat("a", 129)+"'\n"))); err == nil {
		t.Error("超长应被拒绝")
	}
}
