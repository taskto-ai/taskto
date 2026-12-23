//go:build !unix

package ptyio

import "os"

func Resize(*os.File, Size) error { return ErrUnsupported }

func SizeOf(*os.File) (Size, error) { return Size{}, ErrUnsupported }
