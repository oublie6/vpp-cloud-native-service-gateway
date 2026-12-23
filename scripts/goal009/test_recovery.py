import os
import unittest
from unittest.mock import patch

os.environ.setdefault("LAB", "/tmp/g9.mock")
from demo import flow
from recovery import Window, recovered, validate


class Recovery(unittest.TestCase):
    def test_windows(self):
        for bad in ([], [True]+[False]*40, [True]*32+[False], [True]*32+[False]+[True]*19,
                    [True]*30):
            for proto in ("TCP", "UDP"):
                windows = {p: Window() for p in ("TCP", "UDP")}
                for p, w in windows.items():
                    for i, ok in enumerate(bad if p == proto else [True]*32):
                        w.sample(i/10, ok, 20, 3)
                self.assertFalse(recovered(windows))
        for w in windows.values():
            w.sample(4, False, 20, 3)
            for i in range(31):
                w.sample(5+i/10, True, 20, 3)
            self.assertEqual(w.data["stable"], 8)
        self.assertTrue(recovered(windows))

    def test_backend_and_duplicate(self):
        for answer in (("B", 0), ("A", 1)):
            with self.assertRaises(ValueError):
                validate(*answer)

    @patch("demo.os.urandom", return_value=b"x"*64)
    @patch("demo.socket.socket")
    def test_udp_peer_and_payload(self, sock, _):
        for peer, payload in (("198.19.0.21", b"x"*64), ("198.19.0.20", b"bad")):
            sock.return_value.__enter__.return_value.recvfrom.return_value = (
                b"A"+payload, (peer, 18080))
            with self.assertRaises(ValueError):
                flow("UDP")
