"""The live verifier must not type into a low-quota model chooser."""
import importlib.util
import os
from pathlib import Path
from types import SimpleNamespace
import unittest
import time
import signal
from unittest.mock import Mock, patch

spec = importlib.util.spec_from_file_location("harness_check", Path(__file__).with_name("verify_harness.py"))
harness = importlib.util.module_from_spec(spec)
spec.loader.exec_module(harness)


class InputGuardTest(unittest.TestCase):
    def test_live_input_stops_before_any_terminal_write(self):
        warnings = [
            "Approaching rate limits\n1. Switch to gpt-6-luna\n2. Keep current model",
            "You have less than 10% of your 5h limit left.",
            "You have less than 5% of your\n5h limit left.",
            "Usage limit reached",
            "5h limit: only 4% left · resets later",
            "Weekly limit: 10% left",
            "Switch to gpt-6-luna for lower credit usage?",
        ]
        for cls in (harness.HarnessCheck, harness.DesktopHarnessCheck):
            for warning in warnings:
                with self.subTest(outer=cls.__name__, warning=warning):
                    check = cls.__new__(cls)
                    check.teardown = False
                    check.text = lambda: warning
                    check.drain = Mock()
                    check.gui_command = Mock()
                    with patch.object(harness.os, "write") as write:
                        with self.assertRaises(harness.QuotaBlocked):
                            check.send(b"\r")
                        write.assert_not_called()
                    check.gui_command.assert_not_called()

    def test_stopping_the_fixture_does_not_require_model_interaction(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.teardown = True
        check.guard_quota("Approaching rate limits")

    def test_available_quota_does_not_block_normal_input(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.teardown = False
        check.guard_quota("5h limit: 100% left")

    def test_explicit_low_quota_override_never_handles_model_choosers(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.teardown = False
        check.allow_low_quota = True
        check.guard_quota("5h limit: only 4% left")
        for text in ("Approaching rate limits", "Switch to gpt-6-luna", "Usage limit reached"):
            with self.subTest(text=text), self.assertRaises(harness.QuotaBlocked):
                check.guard_quota(text)


class ApprovalDeclineTest(unittest.TestCase):
    def test_decline_waits_without_sending_a_second_interrupt(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.send = Mock()
        check.wait = Mock()
        check.decline_fixture_approval()
        check.send.assert_called_once_with(b"\x1b")
        predicate = check.wait.call_args.args[0]
        self.assertFalse(predicate("Yes, proceed"))
        self.assertFalse(predicate("Thinking... esc to interrupt"))
        self.assertTrue(predicate("Request declined. context left"))


class TurnInterruptionTest(unittest.TestCase):
    def test_waits_for_visible_draft_and_active_turn_before_interrupting(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        calls = []
        check.send = Mock(side_effect=lambda *args, **kw: calls.append(("send", args[0])))
        screens = iter(["› Run the read-only command sleep 30.", "Working (esc to interrupt)", "Turn interrupted"])

        def wait(predicate, label, **kw):
            text = next(screens)
            self.assertTrue(predicate(text), label)
            calls.append(("wait", label))
            return text

        check.wait = Mock(side_effect=wait)
        check.interrupt_fixture_turn()
        self.assertEqual([c[0] for c in calls], ["send", "wait", "send", "wait", "send", "wait"])
        self.assertEqual(calls[2], ("send", b"\r"))
        self.assertEqual(calls[4], ("send", b"\x03"))
        active = check.send.call_args.kwargs["require"]
        self.assertTrue(active("Working (esc to interrupt)"))
        self.assertFalse(active("Command runner failed. context left"))

    def test_no_interrupt_when_turn_never_becomes_active(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.send = Mock()
        check.wait = Mock(side_effect=["draft", RuntimeError("no active turn")])
        with self.assertRaisesRegex(RuntimeError, "no active turn"):
            check.interrupt_fixture_turn()
        self.assertNotIn(b"\x03", [c.args[0] for c in check.send.call_args_list])

    def test_idle_after_slow_inspection_never_receives_interrupt(self):
        for cls in (harness.HarnessCheck, harness.DesktopHarnessCheck):
            with self.subTest(outer=cls.__name__):
                check = cls.__new__(cls)
                check.teardown = False
                check.text = Mock(return_value="Command runner failed. context left")
                check.drain = Mock()
                check.gui_command = Mock()
                with patch.object(harness.os, "write") as write:
                    with self.assertRaisesRegex(RuntimeError, "no key sent"):
                        check.send(b"\x03", require=lambda text: "esc to interrupt" in text.lower())
                    write.assert_not_called()
                check.gui_command.assert_not_called()
                check.text.assert_called_once()


class TranscriptPagingTest(unittest.TestCase):
    def fixture(self, initial, pages):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.teardown = False
        check.text = Mock(return_value=initial)
        check.send = Mock()
        check.wait = Mock(side_effect=pages)
        return check

    def test_stops_at_intermediate_page_before_scrolling_past_marker(self):
        check = self.fixture("ROW-060", ["ROW-025", "ROW-001", "startup notices"])
        text = check.page_to_transcript_text("ROW-001", b"\x1b[5~", "older text")
        self.assertEqual(text, "ROW-001")
        self.assertEqual([c.args[0] for c in check.send.call_args_list], [b"\x1b[5~"] * 2)
        predicate = check.wait.call_args.args[0]
        self.assertFalse(predicate("ROW-025"))
        self.assertTrue(predicate("ROW-001"))

    def test_missing_marker_has_a_bounded_number_of_keypresses(self):
        check = self.fixture("startup", ["page " + str(i) for i in range(8)])
        with self.assertRaisesRegex(RuntimeError, "Transcript paging did not reach"):
            check.page_to_transcript_text("ROW-001", b"\x1b[5~", "older text")
        self.assertEqual(check.send.call_count, 8)

    def test_unmoving_viewport_fails_without_sending_more_keys(self):
        check = self.fixture("ROW-060", [RuntimeError("Timed out: older text")])
        with self.assertRaisesRegex(RuntimeError, "Timed out"):
            check.page_to_transcript_text("ROW-001", b"\x1b[5~", "older text")
        check.send.assert_called_once_with(b"\x1b[5~")

    def test_existing_marker_does_not_send_input(self):
        check = self.fixture("ROW-001", [])
        self.assertEqual(check.page_to_transcript_text("ROW-001", b"\x1b[5~", "older text"), "ROW-001")
        check.send.assert_not_called()


class ComposerVisibilityTest(unittest.TestCase):
    def test_narrow_composer_is_ready_without_shortcut_hint(self):
        self.assertTrue(harness.HarnessCheck.has_composer(
            ">_ OpenAI Codex (v0.171.0)\n› Ask Codex to do anything\nGPT-6.2-Sol default\n⚠ 2 warnings"))

    def test_startup_or_folder_access_without_composer_is_not_ready(self):
        for text in (">_ OpenAI Codex\nloading", "Trust this folder?", ">_ OpenAI Codex\n? for shortcuts"):
            with self.subTest(text=text):
                self.assertFalse(harness.HarnessCheck.has_composer(text))


class OuterReaderTest(unittest.TestCase):
    def test_pty_output_drains_while_inspection_is_idle(self):
        child, fd = harness.pty.fork()
        if child == 0:
            data = b"x" * (2 * 1024 * 1024) + b"READER-DRAINED"
            while data:
                data = data[os.write(1, data):]
            os._exit(0)
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.fd = fd
        os.set_blocking(fd, False)
        check.start_reader()
        reaped = False
        try:
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                pid, status = os.waitpid(child, os.WNOHANG)
                if pid:
                    reaped = True
                    self.assertEqual(status, 0)
                    break
                time.sleep(.01)
            self.assertTrue(reaped, "PTY writer blocked without any inspection polling")
            deadline = time.monotonic() + 1
            while time.monotonic() < deadline:
                with check.reader_lock:
                    tail = check.outer_tail
                if tail.endswith(b"READER-DRAINED"):
                    break
                time.sleep(.01)
            self.assertTrue(tail.endswith(b"READER-DRAINED"))
            self.assertLessEqual(len(tail), 65536)
        finally:
            if not reaped:
                os.kill(child, signal.SIGKILL)
                os.waitpid(child, 0)
            check.stop_reader()
            os.close(fd)


class FolderAccessTest(unittest.TestCase):
    def test_deferred_access_recovers_draft_before_any_model_submission(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.send = Mock()
        check.trust_fixture = Mock()
        check.wait = Mock(side_effect=["Trust this folder?", "composer", "Reply with STAGE2 Literal test text"])
        with patch.object(harness.time, "sleep"):
            check.compose_initial_draft()
        check.trust_fixture.assert_called_once_with("Trust this folder?")
        sent = [call.args[0] for call in check.send.call_args_list]
        self.assertIn(b"\x03", sent)
        self.assertNotIn(b"\r", sent, "draft recovery must not submit a model turn")

    def test_folder_access_is_limited_to_owned_fixture(self):
        check = harness.HarnessCheck.__new__(harness.HarnessCheck)
        check.workspace = "/tmp/st-owned/workspace"
        check.send = Mock()
        with self.assertRaises(RuntimeError):
            check.trust_fixture("Trust this folder? /some/other/repo Trust and continue")
        check.send.assert_not_called()


class NativeWorkspaceDraftTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        spec = importlib.util.spec_from_file_location("native_verifier", Path(__file__).resolve().parents[2] / "scripts/verify-native-harness.py")
        cls.native = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(cls.native)

    def fixture(self, screens):
        check = self.native.NativeCheck.__new__(self.native.NativeCheck)
        check.send = Mock()
        check.wait_terminal = Mock(side_effect=screens)
        check.trust_fixture = Mock()
        return check

    def test_only_submits_after_observing_the_exact_fixture_draft(self):
        check = self.fixture(["Remember the token abc"])
        check.submit_fixture_draft("codex", "Remember the token abc", "Remember the token")
        self.assertEqual([c.args[0] for c in check.send.call_args_list], ["Remember the token abc", b"\r"])

    def test_restored_folder_access_draft_is_not_pasted_twice(self):
        check = self.fixture(["Trust this folder?", "Remember the token abc"])
        check.submit_fixture_draft("codex", "Remember the token abc", "Remember the token")
        check.trust_fixture.assert_called_once()
        self.assertEqual([c.args[0] for c in check.send.call_args_list], ["Remember the token abc", b"\r"])

    def test_unobserved_draft_is_never_submitted_or_replayed(self):
        check = self.fixture([RuntimeError("draft not visible")])
        with self.assertRaises(RuntimeError):
            check.submit_fixture_draft("codex", "Remember the token abc", "Remember the token")
        check.send.assert_called_once_with("Remember the token abc", paste=True)

    def test_deferred_folder_access_submits_only_a_restored_draft(self):
        draft = "Remember the token abc"
        reply = lambda text: "ST6-SOURCE" in text
        for restored in ("› " + draft, "ST6-SOURCE"):
            check = self.fixture(["Trust this folder?", restored, "ST6-SOURCE"])
            check.wait_fixture_reply("codex", reply, draft, "source memory")
            check.trust_fixture.assert_called_once_with("Trust this folder?")
            if restored.startswith("›"):
                check.send.assert_called_once_with(b"\r")
            else:
                check.send.assert_not_called()

    def test_composer_guard_accepts_a_framed_prompt_but_not_previous_output(self):
        check = self.native.NativeDesktopCheck.__new__(self.native.NativeDesktopCheck)
        check.args = SimpleNamespace(workspace_client=True)
        check.gui_command = Mock(return_value="Codex [1]\n   ││› Run the read-only command sleep 30. │\n   ││output › ignored\n")
        self.assertTrue(check.has_composer(check.text()))
        self.assertIn("\n› Run the read-only command sleep 30.", check.text())
        check.gui_command.return_value = "Codex [1]\n   ││output › ignored\n"
        self.assertFalse(check.has_composer(check.text()))

    def test_native_session_without_a_writer_is_empty_during_reattach(self):
        check = self.fixture([])
        check.binary, check.control, check.workspace = "st-next", "/fixture/control", "/fixture/workspace"
        check.remote, check.env = False, {}
        with patch.object(self.native.subprocess, "check_output", return_value='{"writers":null}'):
            self.assertEqual(check.native_request("native.session", {})["writers"], [])


class NativeRemoteIsolationTest(unittest.TestCase):
    def test_native_remote_commands_scope_registry_as_well_as_sockets(self):
        source = Path(__file__).resolve().parents[2] / "scripts/verify-native-harness.py"
        spec = importlib.util.spec_from_file_location("native_harness_check", source)
        native = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(native)
        check = native.NativeCheck.__new__(native.NativeCheck)
        check.base = "/tmp/st-fixture-owned"
        self.assertEqual(check.remote_env(), ["env", "SUPERTREE_TEST_SANDBOX=/tmp/st-fixture-owned", "ST_STATE=/tmp/st-fixture-owned/legacy-state"])


if __name__ == "__main__":
    unittest.main()
