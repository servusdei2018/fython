package vm

import (
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/servusdei2018/fython/pkg/val"
)

type asyncIOWatcher struct {
	stop chan struct{}
	once sync.Once
}

func (w *asyncIOWatcher) stopWatch() {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.stop) })
}

func (l *EventLoop) ioWatcherLoop(fd int, write bool, cb val.Value, args []val.Value, stop <-chan struct{}) {
	tv := unix.NsecToTimeval(int64(5 * time.Millisecond))
	for {
		select {
		case <-stop:
			return
		default:
		}
		var set unix.FdSet
		if fd >= 0 && fd < len(set.Bits)*64 {
			set.Bits[fd/64] |= 1 << (uint(fd) % 64)
		}
		var n int
		var err error
		if write {
			n, err = unix.Select(fd+1, nil, &set, nil, &tv)
		} else {
			n, err = unix.Select(fd+1, &set, nil, nil, &tv)
		}
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			return
		}
		if n > 0 && fd >= 0 && fd < len(set.Bits)*64 && (set.Bits[fd/64]&(1<<(uint(fd)%64))) != 0 {
			select {
			case <-stop:
				return
			default:
			}
			l.CallSoonThreadsafe(func() {
				v := l.vm
				if v == nil {
					v = l.engine.AcquireVM()
					defer l.engine.ReleaseVM(v)
				}
				prevLoop := v.EventLoop()
				v.SetEventLoop(l)
				defer v.SetEventLoop(prevLoop)
				v.execCtx.Call(cb, append([]val.Value(nil), args...), nil)
				if v.execCtx.HasException() {
					v.execCtx.ClearException()
				}
			})
		}
	}
}

func (l *EventLoop) addIOWatcher(fd int, write bool, cb val.Value, args []val.Value) {
	if l == nil || cb.HeaderPtr() == nil {
		return
	}
	w := &asyncIOWatcher{stop: make(chan struct{})}
	l.ioMu.Lock()
	m := l.readers
	if write {
		m = l.writers
	}
	if m == nil {
		m = make(map[int]*asyncIOWatcher)
		if write {
			l.writers = m
		} else {
			l.readers = m
		}
	}
	if old := m[fd]; old != nil {
		old.stopWatch()
	}
	m[fd] = w
	l.ioMu.Unlock()
	go l.ioWatcherLoop(fd, write, cb, args, w.stop)
}

func (l *EventLoop) removeIOWatcher(fd int, write bool) bool {
	if l == nil {
		return false
	}
	l.ioMu.Lock()
	defer l.ioMu.Unlock()
	m := l.readers
	if write {
		m = l.writers
	}
	if m == nil {
		return false
	}
	w, ok := m[fd]
	if ok {
		delete(m, fd)
		w.stopWatch()
	}
	return ok
}

func (l *EventLoop) addIOReader(fd int, cb val.Value, args []val.Value) {
	l.addIOWatcher(fd, false, cb, args)
}

func (l *EventLoop) removeIOReader(fd int) bool {
	return l.removeIOWatcher(fd, false)
}

func (l *EventLoop) addIOWriter(fd int, cb val.Value, args []val.Value) {
	l.addIOWatcher(fd, true, cb, args)
}

func (l *EventLoop) removeIOWriter(fd int) bool {
	return l.removeIOWatcher(fd, true)
}

func (l *EventLoop) closeIOWatchers() {
	if l == nil {
		return
	}
	l.ioMu.Lock()
	for fd, w := range l.readers {
		w.stopWatch()
		delete(l.readers, fd)
	}
	for fd, w := range l.writers {
		w.stopWatch()
		delete(l.writers, fd)
	}
	l.ioMu.Unlock()
}
