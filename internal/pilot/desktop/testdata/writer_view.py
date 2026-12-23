"""Check the embedded Writer helper's controller handoff without opening a window."""
import runpy
import unittest
from types import SimpleNamespace
from unittest.mock import PropertyMock, patch

wait_for_preview = runpy.run_path("writer.py")["wait_for_preview"]


class ViewTest(unittest.TestCase):
    def setUp(self):
        self.current = PropertyMock()
        self.doc = type("Document", (), {"CurrentController": self.current})()
        self.preview = SimpleNamespace(ViewControllerName="PrintPreview")

    def test_wait_for_replacement(self):
        # The outgoing controller may be disposed. Never query its view.
        old = object()
        self.current.side_effect = [old, old, self.preview]
        wait_for_preview(self.doc, old)
        self.assertEqual(self.current.call_count, 3)

    def test_preview_never_available(self):
        old = SimpleNamespace(ViewControllerName="Default")
        self.current.return_value = old
        with self.assertRaisesRegex(RuntimeError, "preview unavailable"):
            wait_for_preview(self.doc, old)
        self.assertEqual(self.current.call_count, 20)

    def test_wrong_replacement_is_final(self):
        self.current.side_effect = [SimpleNamespace(ViewControllerName="Default"), self.preview]
        with self.assertRaisesRegex(RuntimeError, "target changed"):
            wait_for_preview(self.doc, object())
        self.assertEqual(self.current.call_count, 1)


if __name__ == "__main__":
    with patch("time.sleep"):
        unittest.main()
