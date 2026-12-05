package pins

import (
	"bytes"
	"encoding/binary"
	"fullstackedorg/fullstacked/internal/store"
	"fullstackedorg/fullstacked/types"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseOpenLink(t *testing.T) {
	ok := []struct{ link, project, query string }{
		{"fullstacked://open/demo", "demo", ""},
		{"fullstacked:///run/cloud?project=x", "cloud", "project=x"},
		{"fullstacked:run/tools/demo", "tools/demo", ""},
		{"fullstacked:///open/demo", "demo", ""},
		{"fullstacked:open/demo", "demo", ""},
		{"fullstacked://open/demo?x=1", "demo", "x=1"},
		{"fullstacked:///open/demo/?x=1&y=a%20b#frag", "demo", "x=1&y=a%20b"},
		{"fullstacked://open/dock%20returns?dock=3", "dock returns", "dock=3"},
		{"fullstacked://open/cloud/workspace/demo", "cloud/workspace/demo", ""},
		{"fullstacked://open/cloud%2Fworkspace%2Fdemo", "cloud/workspace/demo", ""},
		{"fullstacked://open/./demo", "demo", ""},
		{"fullstacked://open/caf%C3%A9", "café", ""},
	}
	for _, c := range ok {
		parsed, err := ParseOpenLink(c.link)
		if err != nil {
			t.Fatalf("%s: %v", c.link, err)
		}
		action := ActionOpen
		if strings.Contains(c.link, "run/") {
			action = ActionRun
		}
		if parsed.Action != action || parsed.Project != c.project || parsed.Query != c.query {
			t.Fatalf("%s: %+v", c.link, parsed)
		}
		if !IsOpenLink(c.link) {
			t.Fatalf("%s: not an open link", c.link)
		}
	}

	refused := []string{
		"",
		"https://open/demo",
		"fullstacked:///command/ls",
		"fullstacked://open/",
		"fullstacked://run/",
		"fullstacked://running/demo",
		"fullstacked://run/../secret",
		"fullstacked://open/?x=1",
		"fullstacked://open/..",
		"fullstacked://open/../secret",
		"fullstacked://open/demo/../../secret",
		"fullstacked://open/%2E%2E/secret",
		"fullstacked://open/..%2Fsecret",
		"fullstacked://open//etc",
		"fullstacked://open/%2Fetc",
		"fullstacked://open/C:%5CWindows",
		"fullstacked://open/demo%5C..%5C..",
		"fullstacked://open/demo%00",
		"fullstacked://open/%ZZ",
	}
	for _, link := range refused {
		if parsed, err := ParseOpenLink(link); err == nil {
			t.Fatalf("%q: accepted as %+v", link, parsed)
		}
	}

	if link := LinkFor(ActionOpen, "dock returns", "dock=3"); link != "fullstacked:///open/dock%20returns?dock=3" {
		t.Fatal(link)
	}
	if link := LinkFor(ActionOpen, "cloud/ws/demo", ""); link != "fullstacked:///open/cloud/ws/demo" {
		t.Fatal(link)
	}
	if link := LinkFor(ActionRun, "cloud", "project=x"); link != "fullstacked:///run/cloud?project=x" {
		t.Fatal(link)
	}
}

func testPNG(t *testing.T, w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIsOpenLink(t *testing.T) {
	for link, want := range map[string]bool{
		"fullstacked://open/demo":        true,
		"fullstacked:///open/demo?x=1":   true,
		"fullstacked:open/demo":          true,
		"fullstacked:///open/../escape":  true, // refused by ParseOpenLink, still an open link
		"fullstacked:///run/cloud":       true,
		"fullstacked://runs/demo":        false,
		"fullstacked:///command/ls":      false,
		"fullstacked://opened/demo":      false,
		"https://fullstacked.org/open/x": false,
		"":                               false,
	} {
		if got := IsOpenLink(link); got != want {
			t.Errorf("IsOpenLink(%q) = %v, want %v", link, got, want)
		}
	}
}

func TestDecodeIcon(t *testing.T) {
	if _, err := DecodeIcon(nil); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}
	if _, err := DecodeIcon([]byte("GIF89a…")); err == nil || !strings.Contains(err.Error(), "PNG") {
		t.Fatalf("not a PNG: %v", err)
	}
	broken := append([]byte{}, pngSignature...)
	if _, err := DecodeIcon(append(broken, 1, 2, 3)); err == nil || !strings.Contains(err.Error(), "not a valid PNG") {
		t.Fatalf("broken PNG: %v", err)
	}
	if _, err := DecodeIcon(testPNG(t, 64, 64)); err == nil || !strings.Contains(err.Error(), "64×64") {
		t.Fatalf("tiny: %v", err)
	}
	if _, err := DecodeIcon(testPNG(t, 600, 100)); err == nil {
		t.Fatal("a thin icon was accepted")
	}

	// not square: padded with transparency, centered
	img, err := DecodeIcon(testPNG(t, 512, 300))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 512 || img.Bounds().Dy() != 512 {
		t.Fatalf("padded to %v", img.Bounds())
	}
	if img.NRGBAAt(10, 10).A != 0 || img.NRGBAAt(10, 256).A != 255 {
		t.Fatal("the padding is not transparent around a centered icon")
	}
}

func TestResize(t *testing.T) {
	img, _ := DecodeIcon(testPNG(t, 512, 512))
	for _, size := range []int{16, 512, 1024} {
		out := Resize(img, size)
		if out.Bounds().Dx() != size {
			t.Fatalf("%d: %v", size, out.Bounds())
		}
		if c := out.NRGBAAt(size/2, size/2); c.B != 200 || c.A != 255 {
			t.Fatalf("%d: center %v", size, c)
		}
	}
	// a transparent half does not darken the opaque half
	half := image.NewNRGBA(image.Rect(0, 0, 512, 512))
	for y := 0; y < 512; y++ {
		for x := 0; x < 256; x++ {
			half.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
		}
	}
	if c := Resize(half, 16).NRGBAAt(7, 7); c.R != 255 || c.A != 255 {
		t.Fatalf("edge: %v", c)
	}
}

func TestIcoAndIcns(t *testing.T) {
	img, _ := DecodeIcon(testPNG(t, 512, 512))
	dir := t.TempDir()
	icons, err := WriteIcons(img, dir)
	if err != nil {
		t.Fatal(err)
	}

	ico, _ := os.ReadFile(icons.Ico)
	if binary.LittleEndian.Uint16(ico[2:]) != 1 || int(binary.LittleEndian.Uint16(ico[4:])) != len(icoSizes) {
		t.Fatalf("ico header %v", ico[:6])
	}
	for i, size := range icoSizes {
		entry := ico[6+16*i:]
		w := int(entry[0])
		if w == 0 {
			w = 256
		}
		length := binary.LittleEndian.Uint32(entry[8:])
		offset := binary.LittleEndian.Uint32(entry[12:])
		cfg, err := png.DecodeConfig(bytes.NewReader(ico[offset : offset+length]))
		if err != nil || w != size || cfg.Width != size {
			t.Fatalf("ico entry %d: %d, %v, %v", i, w, cfg, err)
		}
	}

	icns, _ := os.ReadFile(icons.Icns)
	if string(icns[:4]) != "icns" || int(binary.BigEndian.Uint32(icns[4:])) != len(icns) {
		t.Fatal("icns header")
	}
	for offset, i := 8, 0; offset < len(icns); i++ {
		length := int(binary.BigEndian.Uint32(icns[offset+4:]))
		cfg, err := png.DecodeConfig(bytes.NewReader(icns[offset+8 : offset+length]))
		if err != nil || cfg.Width != icnsTypes[i].Size || string(icns[offset:offset+4]) != icnsTypes[i].Type {
			t.Fatalf("icns entry %d: %v %v", i, cfg, err)
		}
		offset += length
	}

	adaptive, _ := os.ReadFile(icons.Adaptive)
	if cfg, err := png.DecodeConfig(bytes.NewReader(adaptive)); err != nil || cfg.Width != 432 {
		t.Fatalf("adaptive: %v %v", cfg, err)
	}

	// the OS's own tools read them
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("sips", "-g", "pixelWidth", icons.Icns).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "pixelWidth: 1024") {
			t.Fatalf("sips icns: %s %v", out, err)
		}
		iconset := filepath.Join(t.TempDir(), "icon.iconset")
		if out, err := exec.Command("iconutil", "-c", "iconset", "-o", iconset, icons.Icns).CombinedOutput(); err != nil {
			t.Fatalf("iconutil: %s %v", out, err)
		}
		out, err = exec.Command("sips", "-g", "pixelWidth", icons.Ico).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "pixelWidth: 256") {
			t.Fatalf("sips ico: %s %v", out, err)
		}
	}
}

func pinContext(t *testing.T, root string) *types.Context {
	previous := store.HostRoot
	store.HostRoot = root
	t.Cleanup(func() { store.HostRoot = previous })
	id := store.NewContext(root, root, false)
	t.Cleanup(func() { store.EndContext(id) })
	ctx, _ := store.GetContext(id)
	return ctx
}

func TestPinnedList(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"demo", "dock returns", "cloud/ws/app"} {
		os.MkdirAll(filepath.Join(root, d), 0755)
	}
	shell := pinContext(t, root)
	icon := testPNG(t, 512, 512)

	// the name falls back to the project's directory
	pin, err := AddPin(shell, "fullstacked://open/demo?x=1", "", icon)
	if err != nil {
		t.Fatal(err)
	}
	if pin.Name != "demo" || pin.Directory != "/demo" || pin.Link != "fullstacked:///open/demo?x=1" {
		t.Fatalf("%+v", pin)
	}
	if _, err := os.Stat(pin.Icons.Png[512]); err != nil {
		t.Fatal(err)
	}

	// pinning the same link again replaces its pin, its params in any order
	again, err := AddPin(shell, "fullstacked:///open/demo?x=1", "Demo", icon)
	if err != nil || again.Key != pin.Key || again.Name != "Demo" {
		t.Fatalf("%+v %v", again, err)
	}
	if a, b := keyFor("demo", "a=1&b=2"), keyFor("demo", "b=2&a=1"); a != b {
		t.Fatalf("%s != %s", a, b)
	}
	// the link without a query keeps the project's key
	if keyFor("demo", "") != keyOf("demo") {
		t.Fatal("the pin without a query moved")
	}
	// a run link of the same project and params is the same pin, kept as a
	// run link: it runs what is built, and the link resolves as run
	run, err := AddPin(shell, "fullstacked://run/demo?x=1", "Demo", icon)
	if err != nil || run.Key != pin.Key || run.Link != "fullstacked:///run/demo?x=1" {
		t.Fatalf("%+v %v", run, err)
	}
	if r, err := ResolveLink(shell, "fullstacked:///run/demo?x=1"); err != nil || r.Action != ActionRun || r.Pin == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := ResolveLink(shell, "fullstacked:///open/demo?x=1"); err != nil || r.Action != ActionOpen || r.Pin == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := AddPin(shell, "fullstacked:///open/demo?x=1", "Demo", icon); err != nil {
		t.Fatal(err)
	}

	if _, err := AddPin(shell, "fullstacked://open/dock%20returns?dock=3", "Dock returns", icon); err != nil {
		t.Fatal(err)
	}
	if _, err := AddPin(shell, "fullstacked://open/missing", "", icon); err == nil {
		t.Fatal("pinned a project that doesn't exist")
	}
	if _, err := AddPin(shell, "fullstacked:///command/ls", "", icon); err == nil {
		t.Fatal("pinned a command link")
	}
	if _, err := AddPin(shell, "fullstacked://open/demo", "a\nb", icon); err == nil {
		t.Fatal("a name on two lines")
	}
	if _, err := AddPin(shell, "fullstacked://open/demo", "", []byte("not a png")); err == nil {
		t.Fatal("a pin without a valid icon")
	}

	pins, _ := ListPins(shell)
	if len(pins) != 2 || pins[0].Name != "Demo" || pins[1].Name != "Dock returns" {
		t.Fatalf("%+v", pins)
	}

	// other params still find a pin of the project
	resolved, err := ResolveLink(shell, "fullstacked://open/demo?edited=1")
	if err != nil || resolved.Pin == nil || !resolved.Exists || resolved.Directory != "/demo" || resolved.Query != "edited=1" {
		t.Fatalf("%+v %v", resolved, err)
	}
	resolved, _ = ResolveLink(shell, "fullstacked://open/cloud/ws/app")
	if resolved.Pin != nil || !resolved.Exists {
		t.Fatalf("unpinned: %+v", resolved)
	}
	resolved, _ = ResolveLink(shell, "fullstacked://open/nothing")
	if resolved.Exists {
		t.Fatal("a missing project exists")
	}

	// a context sees the pins in its root only, and pins only there
	cloudRoot := filepath.Join(root, "cloud")
	cloudId := store.NewContext(cloudRoot, cloudRoot, false)
	t.Cleanup(func() { store.EndContext(cloudId) })
	cloud, _ := store.GetContext(cloudId)
	if pins, _ := ListPins(cloud); len(pins) != 0 {
		t.Fatalf("the cloud client sees %+v", pins)
	}
	if _, err := AddPin(cloud, "fullstacked://open/demo", "", icon); err == nil {
		t.Fatal("pinned a project outside the root")
	}
	if pin, err := AddPin(cloud, "fullstacked://open/cloud/ws/app", "App", icon); err != nil || pin.Directory != "/ws/app" {
		t.Fatalf("%+v %v", pin, err)
	}
	if resolved, _ := ResolveLink(cloud, "fullstacked://open/demo"); resolved.Directory != "" || resolved.Pin != nil {
		t.Fatalf("outside the root: %+v", resolved)
	}
	if _, err := RemovePin(cloud, "demo"); err == nil {
		t.Fatal("unpinned a project outside the root")
	}

	// a project's only pin goes with any link of it
	removed, err := RemovePin(shell, "fullstacked://open/demo?whatever")
	if err != nil || removed.Name != "Demo" {
		t.Fatalf("%+v %v", removed, err)
	}
	if _, err := RemovePin(shell, "demo"); err == nil {
		t.Fatal("unpinned twice")
	}
	if _, err := RemovePin(shell, "cloud/ws/app"); err != nil {
		t.Fatal(err)
	}
	if pins, _ := ListPins(shell); len(pins) != 1 {
		t.Fatalf("%+v", pins)
	}
}

// one project, a pin per link: FullStacked Cloud under two authorities
func TestPinsOfOneProject(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "cloud"), 0755)
	shell := pinContext(t, root)
	icon := testPNG(t, 512, 512)

	main, err := AddPin(shell, "fullstacked://open/cloud", "FullStacked Cloud", icon)
	if err != nil {
		t.Fatal(err)
	}
	acme, err := AddPin(shell, "fullstacked://open/cloud?authority=auth.acme.test", "Cloud (Acme)", icon)
	if err != nil {
		t.Fatal(err)
	}
	if main.Key == acme.Key {
		t.Fatal("two links, one pin")
	}
	if pins, _ := ListPins(shell); len(pins) != 2 {
		t.Fatalf("%+v", pins)
	}

	// each link finds its own pin; other params, the one without a query
	for link, want := range map[string]string{
		"fullstacked://open/cloud":                           main.Key,
		"fullstacked://open/cloud?authority=auth.acme.test":  acme.Key,
		"fullstacked:///open/cloud?authority=auth.acme.test": acme.Key,
		"fullstacked://open/cloud?x=2":                       main.Key,
	} {
		resolved, err := ResolveLink(shell, link)
		if err != nil || resolved.Pin == nil || resolved.Pin.Key != want {
			t.Fatalf("%s: %+v %v", link, resolved, err)
		}
	}

	// the project alone is ambiguous, its links aren't
	if _, err := RemovePin(shell, "cloud"); err == nil || !strings.Contains(err.Error(), "2 pins") {
		t.Fatalf("unpinned one of two by the project: %v", err)
	}
	if removed, err := RemovePin(shell, "fullstacked://open/cloud"); err != nil || removed.Key != main.Key {
		t.Fatalf("%+v %v", removed, err)
	}
	// the last one, without its own pin: a link with other params finds it
	resolved, _ := ResolveLink(shell, "fullstacked://open/cloud")
	if resolved.Pin == nil || resolved.Pin.Key != acme.Key {
		t.Fatalf("%+v", resolved)
	}
	if removed, err := RemovePin(shell, "cloud"); err != nil || removed.Key != acme.Key {
		t.Fatalf("%+v %v", removed, err)
	}
}
