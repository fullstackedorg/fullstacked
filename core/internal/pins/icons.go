package pins

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// A pin's icon comes from one PNG (pin -i, or the monogram the runtime lib
// draws), converted here into what every host needs, so they share it:
//
//	icon-<size>.png   16 to 1024, square (iOS, Android, Linux, the rest)
//	adaptive.png      432×432, the icon inside Android's adaptive safe zone
//	icon.ico          Windows: 16 to 256, PNG entries
//	icon.icns         macOS: 16 to 1024, PNG entries
//
// A non-square icon is padded to a square with transparency. One smaller
// than MinIconSize is refused: it would show blurred everywhere.

const MinIconSize = 256

var PngSizes = []int{16, 24, 32, 48, 64, 128, 180, 192, 256, 512, 1024}

var icoSizes = []int{16, 24, 32, 48, 64, 256}

// icns types with PNG data, by size
var icnsTypes = []struct {
	Type string
	Size int
}{
	{"icp4", 16}, {"icp5", 32}, {"icp6", 64},
	{"ic07", 128}, {"ic08", 256}, {"ic09", 512}, {"ic10", 1024},
	{"ic11", 32}, {"ic12", 64}, {"ic13", 256}, {"ic14", 512},
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// DecodeIcon reads a pin's icon: a PNG, at least MinIconSize on its shorter
// side, padded to a square
func DecodeIcon(data []byte) (*image.NRGBA, error) {
	if len(data) == 0 {
		return nil, errors.New("the icon file is empty")
	}
	if !bytes.HasPrefix(data, pngSignature) {
		return nil, errors.New("the icon must be a PNG file")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("the icon is not a valid PNG: " + err.Error())
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if min(w, h) < MinIconSize {
		return nil, fmt.Errorf("the icon is %d×%d, it needs at least %d×%d (512×512 or larger is best)", w, h, MinIconSize, MinIconSize)
	}

	side := max(w, h)
	square := image.NewNRGBA(image.Rect(0, 0, side, side))
	offset := image.Pt((side-w)/2, (side-h)/2)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			square.Set(offset.X+x, offset.Y+y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return square, nil
}

// Resize scales a square image to size×size: an area average when it
// shrinks (each source pixel weighted by how much of it the target pixel
// covers), bilinear when it grows. In premultiplied alpha, so transparent
// pixels don't darken the edges.
func Resize(src *image.NRGBA, size int) *image.NRGBA {
	srcSize := src.Bounds().Dx()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if srcSize == size {
		copy(dst.Pix, src.Pix)
		return dst
	}
	scale := float64(srcSize) / float64(size)

	at := func(x, y int) (r, g, b, a float64) {
		i := src.PixOffset(x, y)
		a = float64(src.Pix[i+3]) / 255
		return float64(src.Pix[i]) * a, float64(src.Pix[i+1]) * a, float64(src.Pix[i+2]) * a, a
	}
	set := func(x, y int, r, g, b, a float64) {
		i := dst.PixOffset(x, y)
		if a <= 0 {
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = 0, 0, 0, 0
			return
		}
		dst.Pix[i] = clamp8(r / a)
		dst.Pix[i+1] = clamp8(g / a)
		dst.Pix[i+2] = clamp8(b / a)
		dst.Pix[i+3] = clamp8(a * 255)
	}

	if scale > 1 {
		for y := 0; y < size; y++ {
			y0, y1 := float64(y)*scale, float64(y+1)*scale
			for x := 0; x < size; x++ {
				x0, x1 := float64(x)*scale, float64(x+1)*scale
				var r, g, b, a, total float64
				for sy := int(y0); sy < int(math.Ceil(y1)) && sy < srcSize; sy++ {
					wy := math.Min(y1, float64(sy+1)) - math.Max(y0, float64(sy))
					for sx := int(x0); sx < int(math.Ceil(x1)) && sx < srcSize; sx++ {
						wx := math.Min(x1, float64(sx+1)) - math.Max(x0, float64(sx))
						w := wx * wy
						pr, pg, pb, pa := at(sx, sy)
						r, g, b, a, total = r+pr*w, g+pg*w, b+pb*w, a+pa*w, total+w
					}
				}
				set(x, y, r/total, g/total, b/total, a/total)
			}
		}
		return dst
	}

	for y := 0; y < size; y++ {
		fy := math.Max(0, (float64(y)+0.5)*scale-0.5)
		y0 := min(int(fy), srcSize-1)
		y1 := min(y0+1, srcSize-1)
		dy := fy - float64(y0)
		for x := 0; x < size; x++ {
			fx := math.Max(0, (float64(x)+0.5)*scale-0.5)
			x0 := min(int(fx), srcSize-1)
			x1 := min(x0+1, srcSize-1)
			dx := fx - float64(x0)
			r00, g00, b00, a00 := at(x0, y0)
			r10, g10, b10, a10 := at(x1, y0)
			r01, g01, b01, a01 := at(x0, y1)
			r11, g11, b11, a11 := at(x1, y1)
			lerp := func(v00, v10, v01, v11 float64) float64 {
				return (v00*(1-dx)+v10*dx)*(1-dy) + (v01*(1-dx)+v11*dx)*dy
			}
			set(x, y, lerp(r00, r10, r01, r11), lerp(g00, g10, g01, g11), lerp(b00, b10, b01, b11), lerp(a00, a10, a01, a11))
		}
	}
	return dst
}

func clamp8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// EncodeICO writes a Windows icon of PNG entries (Windows Vista and later)
func EncodeICO(pngs map[int][]byte) []byte {
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(icoSizes))})
	offset := 6 + 16*len(icoSizes)
	for _, size := range icoSizes {
		dim := uint8(size)
		if size >= 256 {
			dim = 0
		}
		data := pngs[size]
		out.Write([]byte{dim, dim, 0, 0})
		binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&out, binary.LittleEndian, [2]uint32{uint32(len(data)), uint32(offset)})
		offset += len(data)
	}
	for _, size := range icoSizes {
		out.Write(pngs[size])
	}
	return out.Bytes()
}

// EncodeICNS writes a macOS icon of PNG entries
func EncodeICNS(pngs map[int][]byte) []byte {
	var body bytes.Buffer
	for _, entry := range icnsTypes {
		data := pngs[entry.Size]
		body.WriteString(entry.Type)
		binary.Write(&body, binary.BigEndian, uint32(8+len(data)))
		body.Write(data)
	}
	var out bytes.Buffer
	out.WriteString("icns")
	binary.Write(&out, binary.BigEndian, uint32(8+body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

// Adaptive is the icon for Android's adaptive icons: 432×432 (108dp at
// 4x), the icon in the inner 288 (72dp, what a launcher's mask may show),
// on the colour of its corner when that is opaque, else white
func Adaptive(icon *image.NRGBA) *image.NRGBA {
	const size, inner = 432, 288
	background := color.NRGBA{255, 255, 255, 255}
	if c := icon.NRGBAAt(0, 0); c.A == 255 {
		background = c
	}
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	for i := 0; i < len(out.Pix); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = background.R, background.G, background.B, 255
	}
	scaled := Resize(icon, inner)
	offset := (size - inner) / 2
	for y := 0; y < inner; y++ {
		for x := 0; x < inner; x++ {
			s := scaled.NRGBAAt(x, y)
			if s.A == 0 {
				continue
			}
			d := out.NRGBAAt(offset+x, offset+y)
			a := float64(s.A) / 255
			out.SetNRGBA(offset+x, offset+y, color.NRGBA{
				R: clamp8(float64(s.R)*a + float64(d.R)*(1-a)),
				G: clamp8(float64(s.G)*a + float64(d.G)*(1-a)),
				B: clamp8(float64(s.B)*a + float64(d.B)*(1-a)),
				A: 255,
			})
		}
	}
	return out
}

// Icons are the files of a pin's icon, absolute paths
type Icons struct {
	// by size, see PngSizes
	Png      map[int]string `json:"png"`
	Adaptive string         `json:"adaptive"`
	Ico      string         `json:"ico"`
	Icns     string         `json:"icns"`
}

// WriteIcons writes every icon file of icon in dir
func WriteIcons(icon *image.NRGBA, dir string) (Icons, error) {
	icons := Icons{Png: map[int]string{}}
	pngs := map[int][]byte{}
	for _, size := range PngSizes {
		data, err := encodePNG(Resize(icon, size))
		if err != nil {
			return icons, err
		}
		pngs[size] = data
		file := filepath.Join(dir, fmt.Sprintf("icon-%d.png", size))
		if err := os.WriteFile(file, data, 0644); err != nil {
			return icons, err
		}
		icons.Png[size] = file
	}

	adaptive, err := encodePNG(Adaptive(icon))
	if err != nil {
		return icons, err
	}
	icons.Adaptive = filepath.Join(dir, "adaptive.png")
	icons.Ico = filepath.Join(dir, "icon.ico")
	icons.Icns = filepath.Join(dir, "icon.icns")
	for file, data := range map[string][]byte{
		icons.Adaptive: adaptive,
		icons.Ico:      EncodeICO(pngs),
		icons.Icns:     EncodeICNS(pngs),
	} {
		if err := os.WriteFile(file, data, 0644); err != nil {
			return icons, err
		}
	}
	return icons, nil
}
