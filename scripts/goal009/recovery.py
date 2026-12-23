"""一次试验内两个协议各自维护最后一段连续成功，数据错误直接终止。"""


def validate(label, duplicates):
    if label != "A" or duplicates:
        raise ValueError((label, duplicates))


class Window:
    def __init__(self):
        self.data = dict(sent=0, ok=0, consecutive=0)

    def sample(self, now, ok, count, duration):
        d = self.data
        d["sent"] += 1
        if not ok:
            d.setdefault("first_failure", now)
            d["last_failure"] = now
            d["consecutive"] = 0
            d.pop("stable", None)
            d.pop("since", None)
            return
        d["ok"] += 1
        d.setdefault("first_success", now)
        if "first_failure" in d:
            d.setdefault("first_recovery", now)
        d["consecutive"] += 1
        if now - d.setdefault("since", now) >= duration and d["consecutive"] >= count:
            d.setdefault("stable", now)


def recovered(windows):
    return all("stable" in windows[p].data for p in ("TCP", "UDP"))
