// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"fmt"
	"image"
	"image/color"
)

// minGuardContrast is the smallest on/off guard difference (8-bit luma) that
// counts as a frame code rather than flat picture content.
const minGuardContrast = 16

// DecodeFrameIndex samples the cell centers of the frame code band, validates
// both guard pairs and the repeated payload, and returns the source identity
// (before cuts or offsets). Each half is thresholded halfway between its own
// guards, so grey levels, limited range and PQ pictures decode alike.
func DecodeFrameIndex(img image.Image) (int, error) {
	b := img.Bounds()
	cell := b.Dx() / CodeCells
	if cell < 1 || b.Dy() < 16 {
		return 0, fmt.Errorf("image too small")
	}
	y := b.Min.Y + CodeHeight(b.Dy())/2
	luma := func(i int) int {
		return int(color.GrayModel.Convert(img.At(b.Min.X+i*cell+cell/2, y)).(color.Gray).Y)
	}
	n := 0
	for half := 0; half < 2; half++ {
		on, off := luma(0), luma(1)
		if half == 1 {
			on, off = luma(CodeCells-2), luma(CodeCells-1)
		}
		if on-off < minGuardContrast {
			return 0, fmt.Errorf("invalid frame guards in half %d", half)
		}
		mid := (on + off) / 2
		v := 0
		for i := 0; i < CodeBits; i++ {
			if luma(2+half*CodeBits+i) > mid {
				v |= 1 << i
			}
		}
		if half == 1 && v != n {
			return 0, fmt.Errorf("inconsistent frame payload")
		}
		n = v
	}
	return n, nil
}
