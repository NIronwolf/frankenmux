// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"fmt"
	"image"
	"image/color"
)

// DecodeFrameIndex samples cell centers, validates the WB guards and repeated
// eight-bit payload, and returns the source identity (before cuts or offsets).
func DecodeFrameIndex(img image.Image) (int, error) {
	b := img.Bounds()
	cell := b.Dx() / 20
	if cell < 1 || b.Dy() < 8 {
		return 0, fmt.Errorf("image too small")
	}
	bit := func(i int) int {
		c := color.GrayModel.Convert(img.At(b.Min.X+i*cell+cell/2, b.Min.Y+b.Dy()/16)).(color.Gray)
		if c.Y >= 128 {
			return 1
		}
		return 0
	}
	if bit(0) != 1 || bit(1) != 0 || bit(18) != 1 || bit(19) != 0 {
		return 0, fmt.Errorf("invalid frame guards")
	}
	n := 0
	for i := 0; i < 8; i++ {
		v := bit(i + 2)
		if v != bit(i+10) {
			return 0, fmt.Errorf("inconsistent frame payload")
		}
		n |= v << i
	}
	return n, nil
}
