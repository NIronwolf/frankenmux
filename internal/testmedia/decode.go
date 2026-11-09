// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"fmt"
	"image"
	"image/color"
)

// DecodeFrameIndex samples cell centers of both code rows, validates the WB
// guards and repeated eight-bit payloads, and returns the sixteen-bit source
// identity (before cuts or offsets). Row zero holds bits 0-7, row one bits 8-15.
func DecodeFrameIndex(img image.Image) (int, error) {
	b := img.Bounds()
	cell := b.Dx() / 20
	if cell < 1 || b.Dy() < 16 {
		return 0, fmt.Errorf("image too small")
	}
	n := 0
	for row := 0; row < 2; row++ {
		y := b.Min.Y + row*b.Dy()/8 + b.Dy()/16
		bit := func(i int) int {
			c := color.GrayModel.Convert(img.At(b.Min.X+i*cell+cell/2, y)).(color.Gray)
			if c.Y >= 128 {
				return 1
			}
			return 0
		}
		if bit(0) != 1 || bit(1) != 0 || bit(18) != 1 || bit(19) != 0 {
			return 0, fmt.Errorf("invalid frame guards in row %d", row)
		}
		for i := 0; i < 8; i++ {
			v := bit(i + 2)
			if v != bit(i+10) {
				return 0, fmt.Errorf("inconsistent frame payload in row %d", row)
			}
			n |= v << (row*8 + i)
		}
	}
	return n, nil
}
