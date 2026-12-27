//go:build darwin && !ios

package apple

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/mp3tag/mp3tagtest"
)

func TestZZDiag(t *testing.T) {
	ta := newTestAudio(t)
	if !loadAudio() {
		t.Skip("AVFoundation is not available")
	}
	id := uint32(0)
	play := func(name string, src driver.ImageSource) {
		id++
		openPlayer(ta, id, src, false)
		ta.send(id, driver.AudioRequest{Command: driver.AudioPreload})
		ta.wait(id, driver.AudioOpened, 10*time.Second, nil)
		tapPlayer(ta, id)
		ta.send(id, driver.AudioRequest{Command: driver.AudioResume})
		ta.wait(id, driver.AudioEnded, 5*time.Second, nil)
		_, silence, length := tappedSound()
		tapped.Lock()
		start, end, rate, n := tapped.start, tapped.end, tapped.rate, len(tapped.samples)
		tapped.Unlock()
		ta.send(id, driver.AudioRequest{Command: driver.AudioClose})
		fmt.Printf("DIAG %-40s silence %-12v length %-12v start %v end %v rate %d frames %d\n", name, silence, length, start, end, rate, n)
	}
	for round := range 2 {
		for _, f := range mp3tagtest.Files {
			for k := range 3 {
				play(fmt.Sprintf("%d %s local %d", round, f.Name, k), driver.ImageSource{Data: f.Data})
			}
			for k := range 2 {
				play(fmt.Sprintf("%d %s stream %d", round, f.Name, k), driver.ImageSource{URI: mp3tagtest.Serve(t, f.Data, mp3tagtest.Ranges)})
			}
		}
	}
	t.Fail()
}
