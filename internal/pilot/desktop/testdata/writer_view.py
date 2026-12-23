"""Check the embedded Writer helper's controller handoff without opening a window."""
import runpy
import unittest
from types import SimpleNamespace
from unittest.mock import Mock, PropertyMock, patch

bridge = runpy.run_path("writer.py")
wait_for_preview = bridge["wait_for_preview"]


class ViewTest(unittest.TestCase):
    def setUp(self):
        sleeper = patch("time.sleep")
        self.sleep = sleeper.start()
        self.addCleanup(sleeper.stop)
        self.current = PropertyMock()
        self.doc = type("Document", (), {"CurrentController": self.current})()
        self.frame = object()
        self.preview = SimpleNamespace(ViewControllerName="PrintPreview", Frame=self.frame)

    def test_wait_for_replacement(self):
        # The outgoing controller may be disposed. Never query its view.
        old = object()
        self.current.side_effect = [old, old, self.preview]
        wait_for_preview(self.doc, old, self.frame)
        self.assertEqual(self.current.call_count, 3)

    def test_frame_attaches_after_view_change(self):
        self.preview.Frame = None
        self.current.return_value = self.preview
        self.sleep.side_effect = lambda _: setattr(self.preview, "Frame", self.frame)
        wait_for_preview(self.doc, object(), self.frame)
        self.sleep.assert_called_once_with(.025)

    def test_wrong_frame_or_controller_change_is_final(self):
        self.current.return_value = self.preview
        with self.assertRaisesRegex(RuntimeError, "target changed"):
            wait_for_preview(self.doc, object(), object())
        self.sleep.assert_not_called()
        pending = SimpleNamespace(ViewControllerName="PrintPreview", Frame=None)
        self.current.side_effect = [pending, self.preview]
        with self.assertRaisesRegex(RuntimeError, "target changed"):
            wait_for_preview(self.doc, object(), self.frame)
        self.sleep.assert_called_once_with(.025)

    def test_absent_frame_times_out(self):
        self.preview.Frame = None
        self.current.return_value = self.preview
        with self.assertRaisesRegex(RuntimeError, "preview unavailable"):
            wait_for_preview(self.doc, object(), self.frame)
        self.assertEqual(self.sleep.call_count, 20)

    def test_preview_during_last_interval(self):
        old = object()
        self.current.side_effect = lambda: self.preview if self.sleep.call_count == 20 else old
        wait_for_preview(self.doc, old, self.frame)
        self.assertEqual(self.current.call_count, 21)
        self.assertEqual(self.sleep.call_count, 20)
        self.sleep.assert_called_with(.025)

    def test_preview_never_available(self):
        old = SimpleNamespace(ViewControllerName="Default")
        self.current.return_value = old
        with self.assertRaisesRegex(RuntimeError, "preview unavailable"):
            wait_for_preview(self.doc, old, self.frame)
        self.assertEqual(self.current.call_count, 21)
        self.assertEqual(self.sleep.call_count, 20)

    def test_wrong_replacement_is_final(self):
        self.current.side_effect = [SimpleNamespace(ViewControllerName="Default"), self.preview]
        with self.assertRaisesRegex(RuntimeError, "target changed"):
            wait_for_preview(self.doc, object(), self.frame)
        self.assertEqual(self.current.call_count, 1)
        self.sleep.assert_not_called()

    def test_dispatch_waits_for_preview_before_receipt(self):
        doc = Mock(URL="", Text=SimpleNamespace(String=""))
        frame = Mock()
        frame.ContainerWindow.isVisible.return_value = True
        frame.ContainerWindow.isEnabled.return_value = False
        editing = Mock(Frame=frame, Model=doc, ViewControllerName="Default")
        doc.CurrentController = frame.Controller = editing
        doc.isModified.side_effect = lambda: bool(doc.Text.String)
        doc.UndoManager.getAllUndoActionTitles.side_effect = lambda: ["edit"] if doc.Text.String else []

        def notify_edit(*args):
            if doc.Text.String:
                listener = doc.addModifyListener.call_args.args[0]
                listener.modified(SimpleNamespace(Source=doc))

        editing.appendInfobar.side_effect = notify_edit
        desktop = Mock()
        desktop.loadComponentFromURL.return_value = doc
        dispatcher = Mock()
        dispatcher.executeDispatch.return_value.State = 1
        remote = Mock()
        remote.ServiceManager.createInstanceWithContext.side_effect = [desktop, dispatcher]
        channel = Mock()
        channel.recv.side_effect = [
            b"12345678", b'{"action":"set_draft","id":"a","text":"note"}',
            b'{"action":"preview","id":"b"}', b"observe", b"",
        ]

        def replace_controller(_):
            dispatcher.executeDispatch.assert_called_once()
            channel.sendall.assert_not_called()
            doc.CurrentController = frame.Controller = SimpleNamespace(
                Frame=frame, Model=doc, ViewControllerName="PrintPreview")

        self.sleep.side_effect = replace_controller
        run = bridge["run"]
        with patch.dict(run.__globals__, connect=lambda: remote):
            run(channel)
        dispatcher.executeDispatch.assert_called_once_with(frame, ".uno:PrintPreview", "", 0, ())
        channel.sendall.assert_called_once_with(b"preview b\nPrintPreview\nnote")


if __name__ == "__main__":
    unittest.main()
