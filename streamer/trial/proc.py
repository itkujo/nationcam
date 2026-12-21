"""CPU time and memory of one process, on Windows or Linux."""
import os
import sys

if sys.platform == "win32":
    import ctypes
    from ctypes import wintypes as w

    k = ctypes.WinDLL("kernel32", use_last_error=True)
    k.GetProcessTimes.argtypes = [w.HANDLE] + [ctypes.POINTER(w.FILETIME)] * 4

    class Mem(ctypes.Structure):
        _fields_ = [("cb", w.DWORD), ("faults", w.DWORD)] + [
            (n, ctypes.c_size_t) for n in ("peak_ws", "ws", "a", "b", "c", "d", "pagefile", "peak_pagefile")]

    k.K32GetProcessMemoryInfo.argtypes = [w.HANDLE, ctypes.POINTER(Mem), w.DWORD]

    def cpu(p):
        """User plus kernel seconds; also works after the process has ended."""
        t = [w.FILETIME() for _ in range(4)]
        if not k.GetProcessTimes(int(p._handle), *map(ctypes.byref, t)):
            raise ctypes.WinError(ctypes.get_last_error())
        return sum((x.dwHighDateTime << 32 | x.dwLowDateTime) for x in t[2:]) / 1e7

    def mem_mb(p):
        """Working set, MB."""
        m = Mem(cb=ctypes.sizeof(Mem))
        k.K32GetProcessMemoryInfo(int(p._handle), ctypes.byref(m), m.cb)
        return m.ws / 1e6
else:
    def cpu(p):
        f = open(f"/proc/{p.pid}/stat").read().rsplit(")", 1)[1].split()
        return (int(f[11]) + int(f[12])) / os.sysconf("SC_CLK_TCK")

    def mem_mb(p):
        return int(open(f"/proc/{p.pid}/statm").read().split()[1]) * os.sysconf("SC_PAGE_SIZE") / 1e6
