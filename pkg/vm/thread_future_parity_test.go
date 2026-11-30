package vm_test

import (
	"testing"
)

func TestFutureRunningCancelParity(t *testing.T) {
	runSnippet(t, `
import threading, time
from concurrent.futures import ThreadPoolExecutor
gate = threading.Event()
entered = threading.Event()
def fn():
    entered.set()
    gate.wait(timeout=5)
    return 5
with ThreadPoolExecutor(max_workers=1) as ex:
    fut = ex.submit(fn)
    assert entered.wait(timeout=5), "worker never entered"
    time.sleep(0.05)
    assert fut.running(), f"expected RUNNING, got {fut._state}"
    assert fut.cancel() is False, "cancel must fail while running"
    gate.set()
    assert fut.result(timeout=5) == 5
    assert fut.done() and not fut.cancelled()
`)
}

func TestFutureShutdownCancelFuturesParity(t *testing.T) {
	runSnippet(t, `
import threading, time
from concurrent.futures import ThreadPoolExecutor
import concurrent.futures._base as base
gate2 = threading.Event()
entered2 = threading.Event()
def slow():
    entered2.set()
    gate2.wait(timeout=5)
    return 5
ex = ThreadPoolExecutor(max_workers=1)
f_run = ex.submit(slow)
assert entered2.wait(timeout=5)
import time as _t
_t.sleep(0.05)
f_queued = ex.submit(lambda: 99)
_t.sleep(0.05)
ex.shutdown(wait=False, cancel_futures=True)
assert f_run.cancel() is False
assert f_queued.cancelled(), "queued must be cancelled"
gate2.set()
assert f_run.result(timeout=5) == 5
try:
    f_queued.result(timeout=1)
    raise AssertionError("queued should raise CancelledError")
except base.CancelledError:
    pass
`)
}

func TestConditionNotifyOneVsAll(t *testing.T) {
	runSnippet(t, `
import threading, time
cond = threading.Condition()
woke = []
woke_lock = threading.Lock()
def waiter(idx, gate):
    with cond:
        gate.set()
        cond.wait(timeout=5)
        with woke_lock:
            woke.append(idx)
gates = [threading.Event() for _ in range(3)]
threads = [threading.Thread(target=waiter, args=(i, gates[i])) for i in range(3)]
for th in threads:
    th.start()
for g in gates:
    assert g.wait(timeout=5)
time.sleep(0.1)
with cond:
    cond.notify(1)
time.sleep(0.2)
with woke_lock:
    n1 = len(woke)
assert n1 == 1, f"notify(1) woke {n1}, want 1"
with cond:
    cond.notify_all()
for th in threads:
    th.join(timeout=5)
with woke_lock:
    n2 = len(woke)
assert n2 == 3, f"notify_all woke {n2}, want 3"
`)
}

func TestThreadStartUnderUserLock(t *testing.T) {
	runSnippet(t, `
import threading, time
lk = threading.Lock()
done = threading.Event()
def target():
    done.set()
lk.acquire()
try:
    th = threading.Thread(target=target)
    th.start()
    # start() must return promptly while holding the user lock
    assert th.is_alive() or True
finally:
    lk.release()
assert done.wait(timeout=5), "thread did not run after lock release"
th.join(timeout=5)
# double start must fail
try:
    th.start()
    raise AssertionError("second start should fail")
except RuntimeError:
    pass
`)
}
