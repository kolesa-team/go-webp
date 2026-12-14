// The MIT License (MIT)
//
// Copyright (c) 2019 Amangeldy Kadyl
//
// Permission is hereby granted, free of charge, to any person obtaining a copy of
// this software and associated documentation files (the "Software"), to deal in
// the Software without restriction, including without limitation the rights to
// use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of
// the Software, and to permit persons to whom the Software is furnished to do so,
// subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS
// FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
// COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER
// IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN
// CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

package decoder_test

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"time"

	"github.com/kolesa-team/go-webp/v2/decoder"
)

// Decoding every frame of an animation. Each image is the whole canvas
// after the frame, valid until the next call: copy it to keep it.
func ExampleAnimationDecoder() {
	f, err := os.Open("testdata/anim/gif_lossy.webp")
	if err != nil {
		panic(err)
	}
	defer f.Close()
	a, err := decoder.NewAnimationDecoder(f, nil)
	if err != nil {
		panic(err)
	}
	defer a.Release()
	info := a.Info()
	fmt.Printf("%dx%d, %d frames, %d plays, %v\n", info.Width, info.Height, info.FrameCount, info.LoopCount, info.Duration)
	for {
		img, frame, err := a.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err) // the frames before were correct, the rest is lost
		}
		fmt.Println(frame.Index, frame.Start, frame.Duration, frame.Rect, img.Bounds().Size())
	}
	// Output:
	// 50x40, 5 frames, 4 plays, 550ms
	// 0 0s 100ms (0,0)-(30,24) (50,40)
	// 1 100ms 100ms (4,2)-(34,27) (50,40)
	// 2 200ms 30ms (4,2)-(38,30) (50,40)
	// 3 230ms 70ms (8,6)-(42,33) (50,40)
	// 4 300ms 250ms (0,0)-(50,40) (50,40)
}

// Decoding an input already in memory, without a copy, scaled to half its
// size and with a deadline: a still picture is one frame, so the same code
// serves both. data must not change until Release has returned, or until
// NextContext has returned io.EOF or another error that fails the
// AnimationDecoder (see Animation).
func ExampleDecoder_Animation() {
	data, err := os.ReadFile("testdata/anim/gif_lossy.webp")
	if err != nil {
		panic(err)
	}
	d, err := decoder.NewDecoderBytes(data, nil)
	if err != nil {
		panic(err)
	}
	feat := d.GetFeatures()
	fmt.Println("animated:", feat.HasAnimation)
	a, err := d.Animation(&decoder.Options{
		Scale: image.Rect(0, 0, feat.Width/2, feat.Height/2),
		// A service's own bounds; see "Running on a server" in the README.
		Limits: decoder.Limits{MaxPixels: 4096 * 4096, MaxFrames: 2000, MaxTotalPixels: 1 << 28},
	})
	if err != nil {
		panic(err)
	}
	defer a.Release()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for {
		img, frame, err := a.NextContext(ctx)
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err) // errors.Is(err, context.DeadlineExceeded) after a minute
		}
		fmt.Println(frame.Index, frame.Start+frame.Duration, img.Bounds().Size())
	}
	// Output:
	// animated: true
	// 0 100ms (25,20)
	// 1 200ms (25,20)
	// 2 230ms (25,20)
	// 3 300ms (25,20)
	// 4 550ms (25,20)
}

// Refusing an animation over the limits of a service, and serving its
// poster instead: MaxFrames and MaxTotalPixels do not apply to Decode,
// which composites the first frame only.
func ExampleLimitError() {
	data, err := os.ReadFile("testdata/anim/gif_lossy.webp")
	if err != nil {
		panic(err)
	}
	d, err := decoder.NewDecoderBytes(data, nil)
	if err != nil {
		panic(err)
	}
	_, err = d.Animation(&decoder.Options{Limits: decoder.Limits{MaxFrames: 4}})
	var le *decoder.LimitError
	if !errors.As(err, &le) {
		panic(err)
	}
	fmt.Println(errors.Is(err, decoder.ErrLimitExceeded), le.Limit, le.Value, le.Max)
	fmt.Println(err)
	if le.Limit == decoder.LimitFrames || le.Limit == decoder.LimitTotalPixels {
		poster, err := d.Decode()
		if err != nil {
			panic(err)
		}
		fmt.Println("poster", poster.Bounds().Size())
	}
	// Output:
	// true MaxFrames 5 4
	// cannot decode picture: VP8_STATUS_OUT_OF_MEMORY: decoder: input exceeds Limits.MaxFrames (5 > 4)
	// poster (50,40)
}

// Stopping between frames. A NextContext cancelled before any work on the
// frame leaves the AnimationDecoder as it was, so the call may be repeated;
// cancelled later, it fails the AnimationDecoder.
func ExampleAnimationDecoder_NextContext() {
	f, err := os.Open("testdata/anim/gif_lossy.webp")
	if err != nil {
		panic(err)
	}
	defer f.Close()
	a, err := decoder.NewAnimationDecoder(f, nil)
	if err != nil {
		panic(err)
	}
	defer a.Release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = a.NextContext(ctx)
	code, _ := decoder.StatusCode(err)
	fmt.Println(errors.Is(err, context.Canceled), code)
	fmt.Println(err)
	_, frame, err := a.Next()
	fmt.Println(frame.Index, err)
	// Output:
	// true VP8_STATUS_USER_ABORT
	// decoder: frame 0: VP8_STATUS_USER_ABORT: context canceled
	// 0 <nil>
}
