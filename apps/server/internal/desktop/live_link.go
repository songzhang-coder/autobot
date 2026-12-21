package desktop

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// errLiveLinkClosed 链路为空或已释放时返回的哨兵错误，调用方可用 errors.Is 判别。
var errLiveLinkClosed = errors.New("live link closed")

func (l *LiveLink) Latest() (LiveFrame, bool) {
	if l == nil || l.pair == nil {
		return LiveFrame{}, false
	}
	return l.pair.latest()
}

func (l *LiveLink) Poke() <-chan struct{} {
	if l == nil || l.pair == nil {
		return nil
	}
	return l.pair.poke
}

func (l *LiveLink) Preempt() uint64 {
	if l == nil || l.pair == nil {
		return 0
	}
	return l.pair.preemptMs()
}

func (l *LiveLink) Close() {
	if l == nil || l.h == nil || l.pair == nil {
		return
	}
	l.h.Close(l.pair.sessionID)
}

// Act 按该帧像素注入。dropped 表示设备因人操作丢弃。
func (l *LiveLink) Act(ctx context.Context, frameTs uint64, w, h uint32, events []map[string]any) (bool, error) {
	if l == nil || l.pair == nil || l.h == nil || l.h.reg == nil {
		return false, errLiveLinkClosed
	}
	res, err := l.h.reg.BeginRPC(ctx, l.pair.deviceID, map[string]any{
		"type":    "runtime.live.act",
		"frameTs": frameTs,
		"display": 0,
		"spaceW":  w,
		"spaceH":  h,
		"events":  events,
	}, 3*time.Second)
	if err != nil {
		return false, err
	}
	if ok, _ := res["ok"].(bool); !ok {
		msg := strings.TrimSpace(fmt.Sprint(res["message"]))
		if msg == "" || msg == "<nil>" {
			msg = "live act failed"
		}
		return false, fmt.Errorf("%s", msg)
	}
	dropped, _ := res["dropped"].(bool)
	return dropped, nil
}

func asUint64(v any) uint64 {
	switch n := v.(type) {
	case float64:
		if n < 0 {
			return 0
		}
		return uint64(n)
	case int:
		if n < 0 {
			return 0
		}
		return uint64(n)
	case uint64:
		return n
	default:
		return 0
	}
}

// parseLiveJPEG 解析 rc2 JPEG 帧，尺寸取自 JPEG SOF。
func parseLiveJPEG(b []byte) (LiveFrame, bool) {
	if len(b) < 12 || b[0] != 1 {
		return LiveFrame{}, false
	}
	jpeg := b[11:]
	if len(jpeg) == 0 {
		return LiveFrame{}, false
	}
	w, h, ok := jpegSize(jpeg)
	frame := LiveFrame{
		Seq:  binary.BigEndian.Uint32(b[2:6]),
		TS:   binary.BigEndian.Uint32(b[6:10]),
		W:    w,
		H:    h,
		JPEG: append([]byte(nil), jpeg...),
	}
	return frame, ok
}

func jpegSize(b []byte) (w, h uint32, ok bool) {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 0, 0, false
	}
	i := 2
	for i+4 < len(b) {
		if b[i] != 0xff {
			i++
			continue
		}
		for i < len(b) && b[i] == 0xff {
			i++
		}
		if i >= len(b) {
			return 0, 0, false
		}
		marker := b[i]
		i++
		if marker == 0xd8 || marker == 0x01 || (marker >= 0xd0 && marker <= 0xd9) {
			continue
		}
		if i+1 >= len(b) {
			return 0, 0, false
		}
		seglen := int(b[i])<<8 | int(b[i+1])
		if seglen < 2 || i+seglen > len(b) {
			return 0, 0, false
		}
		if marker >= 0xc0 && marker <= 0xc3 && seglen >= 7 {
			h = uint32(b[i+3])<<8 | uint32(b[i+4])
			w = uint32(b[i+5])<<8 | uint32(b[i+6])
			return w, h, w > 0 && h > 0
		}
		i += seglen
	}
	return 0, 0, false
}
