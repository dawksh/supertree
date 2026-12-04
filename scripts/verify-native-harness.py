#!/usr/bin/env python3
"""Explicit live native-client acceptance using the shared guarded Codex workflow.

Run through scripts/test-local.sh. Requires --authenticated and existing auth;
default CI never calls models. Diagnostic screens remain in private namespaces.
"""
import importlib.util
import json
import os
import secrets
from pathlib import Path, PurePosixPath
import re
import shlex
import shutil
import subprocess
import time

source = Path(__file__).resolve().parents[1] / "experiments/terminal-stack/verify_harness.py"
spec = importlib.util.spec_from_file_location("terminal_harness", source)
harness = importlib.util.module_from_spec(spec)
spec.loader.exec_module(harness)


class NativeCheck(harness.HarnessCheck):
    def remote_env(self):
        return ["env", "SUPERTREE_TEST_SANDBOX=" + self.base,
                "ST_STATE=" + str(PurePosixPath(self.base) / "legacy-state")]

    def fixture_parent(self):
        return str(Path(os.environ["SUPERTREE_TEST_SANDBOX"]) / "tmp")

    def attach_command(self):
        if self.args.workspace_client:
            command = [self.binary, "native", "workspace", "--native-state", self.control,
                       "--workspace", getattr(self, "view_workspace_id", self.workspace_id), "--directory", self.workspace]
            if hasattr(self, "recipe_path"):
                command += ["--native-config", self.recipe_path]
            if self.remote:
                command = [*self.remote_env(), *command]
            return command
        command = [self.binary, "native", "attach", "--state", self.state,
                   "--terminal", "codex", "--generation", "1"]
        if self.remote:
            command = [*self.remote_env(), *command]
        return command

    def prepare_view(self):
        # Host inspection may be ready before the outer client acquires its
        # terminal. Wait for its actual alternate screen before typing. Native
        # startup no longer performs the legacy UI dependency's colour probe.
        if not hasattr(self, "reader_lock"):
            return
        deadline = time.monotonic() + 15
        while time.monotonic() < deadline:
            self.ensure_attached()
            with self.reader_lock:
                ready = b"\x1b[?1049h" in self.outer_tail
            if ready:
                if self.args.workspace_client:
                    until = time.monotonic() + 10
                    while time.monotonic() < until:
                        if "codex" in self.native_request("native.session", {}).get("writers", []):
                            return
                        time.sleep(.05)
                    raise RuntimeError("workspace compositor did not attach its Codex pane")
                return
            time.sleep(.05)
        raise RuntimeError("native client did not acquire its outer terminal")

    def desktop_runtime(self):
        # WezTerm appends its own Unix-socket basename. Keep that path short
        # while all runtime files still remain in the isolated runner.
        path = Path(os.environ["SUPERTREE_TEST_SANDBOX"]) / ("gui-" + self.root.name[-8:])
        path.mkdir(mode=0o700, exist_ok=True)
        return path

    def run(self, command):
        if self.remote:
            command = [*self.remote_env(), *command]
        return super().run(command)

    def request(self, operation, value):
        command = [self.binary, "terminal", operation, "--state", self.state]
        if self.remote:
            command = self.ssh + ["--", self.args.ssh, shlex.join(
                [*self.remote_env(), *command])]
        return json.loads(subprocess.check_output(command, input=json.dumps(value),
                          env=self.env, text=True, stderr=subprocess.PIPE, timeout=20))

    def native_request(self, method, value):
        command = [self.binary, "native", "invoke", "--native-state", self.control,
                   "--directory", self.workspace, "--method", method]
        if self.remote:
            command = self.ssh + ["--", self.args.ssh, shlex.join(
                [*self.remote_env(), *command])]
        response = json.loads(subprocess.check_output(command, input=json.dumps(value),
                              env=self.env, text=True, stderr=subprocess.PIPE, timeout=20))
        if method == "native.session" and response.get("writers") is None:
            response["writers"] = []
        return response

    def executable(self, name):
        if self.remote:
            value = self.run(["/bin/sh", "-c", 'command -v "$1"', "fixture", name]).strip()
        else:
            value = shutil.which(name, path=self.env.get("PATH"))
        if not value or not value.startswith("/"):
            raise RuntimeError("required fixture executable is unavailable")
        return value

    def start(self):
        if self.remote:
            path = PurePosixPath(self.base)
            if not self.base.startswith("/tmp/st-") or ".." in path.parts:
                raise ValueError("explicit private /tmp/st-* remote namespace required")
            self.run(["mkdir", "-m", "700", self.workspace, self.state])
            home = self.run(["/bin/sh", "-c", 'printf "%s" "$HOME"']).strip()
            path = self.run(["/bin/sh", "-c", 'printf "%s" "$PATH"']).strip()
            child_env = dict(HOME=home, PATH=path, LANG="C.UTF-8", ST_AGENT_TOOLS="0")
        else:
            for name in ("workspace", "host", "home"):
                (self.root / name).mkdir(mode=0o700)
            keys = ("HOME", "PATH", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "CODEX_HOME",
                    "ST_AGENT_TOOLS", "SUPERTREE_TEST_SANDBOX", "SSL_CERT_FILE", "SSL_CERT_DIR",
                    "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY")
            child_env = {key: self.env[key] for key in keys if key in self.env}
        self.run(["git", "-C", self.workspace, "init", "-q", "-b", "main"])
        if self.args.workspace_client:
            self.control = str(PurePosixPath(self.base) / "native-core")
            self.run([self.binary, "native", "daemon", "start", "--native-state", self.control,
                      "--directory", self.workspace, "--worktree-root", str(PurePosixPath(self.base) / "trees")])
            self.workspace_id = self.native_request("workspace.inspect", {})["workspaces"][0]["id"]
            self.state = str(PurePosixPath(self.control) / "native-host")
        else:
            self.workspace_id = "native-fixture"
        status = json.loads(self.run([self.binary, "terminal", "host", "start", "--state", self.state]))
        self.epoch = status["epoch"]
        self.started = True
        codex = [self.executable(self.args.codex_bin), "--no-daemon", "--sandbox", "read-only",
                 "--ask-for-approval", "on-request", "-c", 'approvals_reviewer="user"',
                 "-c", "check_for_update_on_startup=false", "--cd", self.workspace]
        if self.args.suppress_model_offer:
            codex += ["-c", "notice.hide_rate_limit_model_nudge=true"]
        if self.args.model:
            codex += ["--model", self.args.model]
        programs = [("codex", codex), ("editor", [self.executable(self.args.nvim), "--clean", "--cmd", "set noswapfile"]),
                    ("shell", [self.executable("zsh"), "-f", "-i"])]
        for ident, argv in programs:
            launch = dict(request_id="fixture-" + ident, terminal_id=ident, generation=1,
                          definition=dict(workspace_id=self.workspace_id, executable=argv[0], args=argv[1:],
                                          directory=self.workspace, environment=child_env, columns=140, rows=40))
            result = self.request("ensure", dict(epoch=self.epoch, launch=launch))["info"]
            if result["state"] != "running":
                raise RuntimeError("native fixture program did not start")
        if self.args.workspace_client:
            tabs = [dict(id=ident, name=ident, root=ident + "-pane",
                         nodes=[dict(id=ident + "-pane", kind="pane", terminal_id=ident)])
                    for ident, _ in programs]
            document = dict(version=1, workspace_id=self.workspace_id,
                            terminals=[dict(id=ident) for ident, _ in programs], tabs=tabs, loans=[])
            self.native_request("buffer.save", dict(edits=[dict(expected_revision=0, buffer=document)]))
        self.fixture_env, self.fixture_programs = child_env, programs
        self.pids = [frame["PID"] for frame in self.frames()]
        self.attach()
        initial = self.wait(lambda text: "Trust this folder?" in text or (
            "Codex" in text and ("? for shortcuts" in text or "context left" in text)), "native authenticated startup")
        if "Trust this folder?" in initial:
            self.trust_fixture(initial)
            self.wait(lambda text: "Trust this folder?" not in text and (
                "? for shortcuts" in text or "context left" in text), "native composer after folder access")
        self.observe("real_harness_ui_startup")

    def frames(self):
        status = json.loads(self.run([self.binary, "terminal", "inventory", "--state", self.state]))["status"]
        return [dict(PID=info.get("pid", 0)) for info in status["terminals"]]

    def text(self):
        if self.remote:
            # One SSH round trip per observation; screen inspection remains
            # bounded to sixteen rows in each host request.
            script = '''import json,subprocess,sys
binary,state,epoch=sys.argv[1:]
cells=[]
height=40
for row in range(0,height,16):
 request=dict(epoch=epoch,target=dict(terminal_id="codex",generation=1),row=row,rows=16)
 frame=json.loads(subprocess.check_output([binary,"terminal","screen","--state",state],input=json.dumps(request).encode()))["screen"]
 cells.extend(frame["cells"])
 width=frame["columns"]
print("\\n".join("".join(cell.get("t"," ") for cell in cells[i:i+width]) for i in range(0,len(cells),width)))
'''
            return self.run(["python3", "-c", script, self.binary, self.state, self.epoch])
        cells = []
        first = self.request("screen", dict(epoch=self.epoch, target=dict(terminal_id="codex", generation=1), row=0, rows=16))["screen"]
        width, height = first["columns"], first["height"]
        cells.extend(first["cells"])
        for row in range(16, height, 16):
            cells.extend(self.request("screen", dict(epoch=self.epoch,
                         target=dict(terminal_id="codex", generation=1), row=row, rows=16))["screen"]["cells"])
        return "\n".join("".join(cell.get("t", " ") for cell in cells[i:i + width])
                         for i in range(0, len(cells), width))

    def native_screen(self, terminal_id):
        if self.remote:
            script = '''import json,subprocess,sys
binary,state,epoch,ident=sys.argv[1:]
cells=[]
def frame(row):
 value=dict(epoch=epoch,target=dict(terminal_id=ident,generation=1),row=row,rows=16)
 return json.loads(subprocess.check_output([binary,"terminal","screen","--state",state],input=json.dumps(value).encode()))["screen"]
first=frame(0);cells.extend(first["cells"]);width,height=first["columns"],first["height"]
for row in range(16,height,16):cells.extend(frame(row)["cells"])
print("\\n".join("".join(c.get("t"," ") for c in cells[i:i+width]) for i in range(0,len(cells),width)))
'''
            return self.run(["python3", "-c", script, self.binary, self.state, self.epoch, terminal_id])
        first = self.request("screen", dict(epoch=self.epoch, target=dict(terminal_id=terminal_id, generation=1), row=0, rows=16))["screen"]
        cells, width, height = list(first["cells"]), first["columns"], first["height"]
        for row in range(16, height, 16):
            cells.extend(self.request("screen", dict(epoch=self.epoch, target=dict(terminal_id=terminal_id, generation=1), row=row, rows=16))["screen"]["cells"])
        return "\n".join("".join(c.get("t", " ") for c in cells[i:i+width]) for i in range(0, len(cells), width))

    def await_native(self, predicate, label, timeout=30):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            self.ensure_attached()
            data = self.native_request("native.session", {})
            if predicate(data):
                time.sleep(.2)  # Allow the client's matching operation reply to arrive.
                return data
            time.sleep(.1)
        raise RuntimeError("Timed out: " + label)

    def wait_terminal(self, ident, predicate, label, timeout=90):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            self.ensure_attached()
            text = self.native_screen(ident)
            self.guard_quota(text)
            if predicate(text):
                return text
            time.sleep(.15)
        raise RuntimeError("Timed out: " + label)

    def submit_fixture_draft(self, ident, prompt, fragment):
        for attempt in range(2):
            self.send(prompt, paste=True)
            text = self.wait_terminal(ident, lambda t: "Trust this folder?" in t or fragment in " ".join(t.split()), "fixture draft before submission", timeout=20)
            if "Trust this folder?" in text:
                self.trust_fixture(text)
                restored = self.wait_terminal(ident, lambda t: "Trust this folder?" not in t, "fixture folder access")
                if fragment in " ".join(restored.split()):
                    self.send(b"\r")
                    return
                continue
            self.send(b"\r")
            return
        raise RuntimeError("folder access repeatedly consumed the disposable draft")

    def wait_fixture_reply(self, ident, reply, draft_start, label):
        trust = "Trust this folder?"
        text = self.wait_terminal(ident, lambda t: reply(t) or trust in t, label)
        if trust not in text or reply(text):
            return
        self.trust_fixture(text)
        draft = re.compile(r"^[ \t]*› " + re.escape(draft_start), re.M)
        text = self.wait_terminal(ident, lambda t: trust not in t and (reply(t) or draft.search(t)),
                                  "reply or restored draft after folder access")
        if not reply(text):
            self.send(b"\r")
            self.wait_terminal(ident, reply, label)

    def conversation_ids(self, cwd):
        # Read only IDs for our exact disposable cwd. Never inspect another
        # conversation, its transcript, auth data, or modify the harness store.
        script = '''import json,os,pathlib,sqlite3,sys
home=pathlib.Path(os.environ.get("CODEX_HOME",str(pathlib.Path.home()/".codex")))
result=set()
for path in list(home.glob("state_*.sqlite"))[:8]:
 conn=sqlite3.connect(path.as_uri()+"?mode=ro",uri=True,timeout=5)
 try:
  columns={row[1] for row in conn.execute("PRAGMA table_info(threads)")}
  if {"id","cwd"}.issubset(columns):
   result.update(row[0] for row in conn.execute("SELECT id FROM threads WHERE cwd=? LIMIT 16",(sys.argv[1],)))
 finally:conn.close()
print(json.dumps(sorted(result)))
'''
        return set(json.loads(self.run(["python3", "-c", script, cwd])))

    @staticmethod
    def saved(data, workspace_id):
        return next(b for b in data["buffers"]["buffers"] if b["buffer"]["workspace_id"] == workspace_id)["buffer"]

    def switch_buffer(self, workspace_id, terminal_id):
        self.send(b"\x1bw")
        time.sleep(.2)
        self.send(workspace_id, paste=True)
        time.sleep(.2)
        self.send(b"\r")
        self.await_native(lambda d: terminal_id in d["writers"], "selected buffer writer")
        self.view_workspace_id = workspace_id

    def check(self):
        if self.args.workspace_only:
            self.detach()
        else:
            super().check()
        if self.args.workspace_scenarios:
            inventory = json.loads(self.run([self.binary, "terminal", "inventory", "--state", self.state]))["status"]
            if any(t["state"] != "running" for t in inventory["terminals"]):
                raise RuntimeError("base acceptance exited a fixture program before workspace scenarios")
            self.workspace_scenarios()

    def workspace_scenarios(self):
        original_workspace = self.workspace_id
        second = str(PurePosixPath(self.base) / "trees" / "second")
        self.run(["git", "-C", self.workspace, "-c", "user.name=Native acceptance", "-c", "user.email=native-test@example.invalid", "commit", "--allow-empty", "-qm", "fixture"])
        self.run(["git", "-C", self.workspace, "worktree", "add", "-q", "-b", "acceptance-second", second])
        discovered = self.native_request("workspace.inspect", {})
        second_id = next(w["id"] for w in discovered["workspaces"] if w["path"] == second)
        tabs = []
        for ident, argv in self.fixture_programs:
            target = "b-" + ident
            args = list(argv)
            if ident == "codex":
                args[args.index("--cd")+1] = second
            launch = dict(request_id="fixture-" + target, terminal_id=target, generation=1,
                          definition=dict(workspace_id=second_id, executable=args[0], args=args[1:],
                                          directory=second, environment=self.fixture_env, columns=140, rows=40))
            info = self.request("ensure", dict(epoch=self.epoch, launch=launch))["info"]
            if info["state"] != "running":
                raise RuntimeError("second worktree program did not start")
            tabs.append(dict(id=ident, name=ident, root=target+"-pane", nodes=[dict(id=target+"-pane", kind="pane", terminal_id=target)]))
        doc = dict(version=1, workspace_id=second_id, terminals=[dict(id="b-"+ident) for ident, _ in self.fixture_programs], tabs=tabs, loans=[])
        self.native_request("buffer.save", dict(edits=[dict(expected_revision=0, buffer=doc)]))
        self.recipe_path = str(PurePosixPath(self.base) / "native-recipes.toml")
        recipe = "version=1\n[theme]\nmotion='subtle'\n"
        for ident, argv in self.fixture_programs:
            role = "agent" if ident == "codex" else ident
            if role == "agent":
                cd = argv.index("--cd")
                argv = argv[:cd] + argv[cd+2:]
            recipe += f"[programs.{role}]\nrole='{role}'\nfresh_argv={json.dumps(argv)}\ncwd='.'\n"
        self.run(["python3", "-c", "import os,pathlib,sys;p=pathlib.Path(sys.argv[1]);p.write_text(sys.argv[2]);p.chmod(0o600)", self.recipe_path, recipe])
        self.attach()
        self.await_native(lambda d: "codex" in d["writers"], "original conversation attachment")
        nonce = "MEMORY-" + secrets.token_hex(6)
        self.submit_fixture_draft("codex", "Remember the token " + nonce + ". Reply with ST6 and SOURCE joined by a hyphen. No tools.", "Remember the token")
        self.wait_fixture_reply("codex", lambda t: "ST6-SOURCE" in t, "Remember the token " + nonce, "source conversation memory")
        original_ids = self.conversation_ids(self.workspace)
        if len(original_ids) != 1:
            raise RuntimeError("could not identify exactly one original fixture conversation")

        self.send(b"\x1b2")
        self.await_native(lambda d: "editor" in d["writers"], "editor slot")
        self.send(b"i")
        self.send("ST6_UNSAVED 界 é 👩‍💻", paste=True)
        self.wait_terminal("editor", lambda t: "ST6_UNSAVED" in t and "界" in t, "unsaved real editor")
        self.send(b"\x1b1")
        self.await_native(lambda d: "codex" in d["writers"], "agent slot")
        self.send(b"\x1bm")
        time.sleep(.2)
        self.send(b"\r")
        self.await_native(lambda d: len(self.saved(d, original_workspace)["loans"]) == 1 and "editor" in d["writers"], "local merge")
        self.send(b"\x1bH")
        self.await_native(lambda d: self.saved(d, original_workspace)["tabs"][0]["nodes"][-1].get("children", [None])[0] != "codex-pane", "move unsaved editor left")
        self.send(b"\x1bR\x1b[C\r")
        self.await_native(lambda d: any(n.get("ratio") == 55 for n in self.saved(d, original_workspace)["tabs"][0]["nodes"]), "resize merged panes")
        self.send(b"\x1bz")
        self.await_native(lambda d: "editor" in d["writers"] and "codex" not in d["writers"], "zoom editor")
        self.send(b"\x1bz\x1bu")
        self.await_native(lambda d: not self.saved(d, original_workspace)["loans"], "return merged editor")
        self.send(b"\x1b2")
        self.await_native(lambda d: "editor" in d["writers"], "returned editor")
        self.wait_terminal("editor", lambda t: "ST6_UNSAVED" in t and "界" in t, "preserved editor contents")
        self.observe("native_local_merge_preserves_unsaved_editor")

        self.send(b"\x1b3")
        self.await_native(lambda d: "shell" in d["writers"], "shell slot")
        self.send("sleep 45 &\n")
        time.sleep(.2)
        self.send(b"\x1bo\r")
        self.await_native(lambda d: not self.saved(d, original_workspace)["tabs"][2].get("root"), "hide shell")
        self.send(b"\x1bo")
        time.sleep(.2)
        self.send(b"\x1b[B" * 7 + b"\r")
        self.await_native(lambda d: "shell" in d["writers"], "restore same shell")
        self.observe("native_hide_restore_preserves_shell_job")

        self.send(b"\x1b1")
        self.await_native(lambda d: "codex" in d["writers"], "original agent before fresh")
        before = self.native_request("native.session", {})
        self.send(b"\x1bv\x1b")
        time.sleep(.3)
        if len(self.native_request("native.session", {})["host"]["terminals"]) != 6:
            raise RuntimeError("cancelled split started a program")
        self.send(b"\x1bv")
        time.sleep(.2)
        self.send(b"\r")
        data = self.await_native(lambda d: len(d["host"]["terminals"]) == 7, "fresh independent harness")
        original_terms = {t["terminal_id"] for t in before["host"]["terminals"]}
        fresh_id = next(t["terminal_id"] for t in data["host"]["terminals"] if t["terminal_id"] not in original_terms)
        text = self.wait_terminal(fresh_id, lambda t: "Trust this folder?" in t or self.has_composer(t), "fresh harness startup")
        if "Trust this folder?" in text:
            self.trust_fixture(text)
            self.wait_terminal(fresh_id, lambda t: "Trust this folder?" not in t, "fresh folder access")
        fresh_draft = "Reply with ST6, FRESH and " + secrets.token_hex(3)
        self.submit_fixture_draft(fresh_id, fresh_draft + " joined by hyphens. No tools.", fresh_draft)
        self.wait_fixture_reply(fresh_id, lambda t: "ST6-FRESH-" in t, fresh_draft, "fresh conversation response")
        if len(self.conversation_ids(self.workspace) - original_ids) != 1:
            raise RuntimeError("fresh harness did not create a distinct conversation")
        if nonce in self.native_screen(fresh_id):
            raise RuntimeError("fresh harness inherited source conversation")
        self.observe("fresh_harness_has_distinct_conversation")

        self.switch_buffer(second_id, "b-codex")
        self.send(b"\x1bV")
        time.sleep(.2)
        self.send(b"\r")
        data = self.await_native(lambda d: any(l["terminal_id"] == "codex" for l in self.saved(d, original_workspace)["loans"]) and "codex" in d["writers"], "cross-tree borrow")
        self.submit_fixture_draft("codex", "Reply with BORROWED, a hyphen, then the token I asked you to remember earlier. No tools.", "Reply with BORROWED")
        self.wait_fixture_reply("codex", lambda t: "BORROWED-"+nonce in t, "Reply with BORROWED", "borrowed original conversation memory")
        self.observe("cross_tree_loan_preserves_conversation")
        self.detach(crash=True)
        self.attach()
        self.await_native(lambda d: "codex" in d["writers"] and bool(self.saved(d, original_workspace)["loans"]), "borrow after UI death")
        self.wait_terminal("codex", lambda t: "BORROWED-"+nonce in t, "same borrowed conversation after UI death")
        self.observe("borrowed_conversation_survives_client_death")
        # A's first pane is the stable source holder; Enter recalls its terminal.
        self.switch_buffer(original_workspace, fresh_id)
        self.send(b"\r")
        self.await_native(lambda d: not self.saved(d, original_workspace)["loans"], "source holder recall")
        self.switch_buffer(second_id, "b-codex")
        self.send(b"\x1bV")
        time.sleep(.2)
        self.send(b"\r")
        self.await_native(lambda d: bool(self.saved(d, original_workspace)["loans"]) and "codex" in d["writers"], "repeat borrow")
        self.send(b"\x1bu")
        final = self.await_native(lambda d: not self.saved(d, original_workspace)["loans"], "return from destination")
        old = {t["terminal_id"]: (t["pid"], t["generation"], t["workspace_id"]) for t in before["host"]["terminals"]}
        for t in final["host"]["terminals"]:
            if t["terminal_id"] in old and (t["pid"], t["generation"], t["workspace_id"]) != old[t["terminal_id"]]:
                raise RuntimeError("placement operation replaced a program or changed ownership")
        if not original_ids.issubset(self.conversation_ids(self.workspace)):
            raise RuntimeError("handoff lost the original harness conversation")
        self.observe("source_recall_and_destination_return_preserve_identity")
        self.detach()

    def close(self):
        self.teardown = True
        expected = 7 if self.args.workspace_only else 14 if self.args.workspace_scenarios else 8
        failed = len(self.observations) != expected
        if failed and self.started:
            try:
                (self.root / "host-screen.txt").write_text(NativeCheck.text(self))
            except Exception:
                pass
        try:
            if self.child is not None:
                self.detach(crash=True)
        finally:
            if hasattr(self, "control"):
                self.run([self.binary, "native", "daemon", "stop", "--native-state", self.control,
                          "--directory", self.workspace])
            if self.started:
                self.run([self.binary, "terminal", "host", "stop", "--state", self.state, "--force"])
            if failed:
                destination = Path(__file__).resolve().parents[1] / ".dev" / ("native-failure-" + self.root.name)
                destination.mkdir(mode=0o700)
                for name in ("last-screen.txt", "host-screen.txt", "gui.log", "cli-error.txt", "outer-tail.bin"):
                    source = self.root / name
                    if source.is_file():
                        shutil.copyfile(source, destination / name)
                        (destination / name).chmod(0o600)
                print("Private native diagnostics: " + str(destination), flush=True)
            shutil.rmtree(self.root)


class NativeDesktopCheck(harness.DesktopHarnessCheck, NativeCheck):
    def prepare_view(self):
        if self.args.workspace_client:
            self.wait(lambda text: "1 codex" in text.lower() and "2 nvim" in text.lower()
                      and "Connecting…" not in text and "Resizing…" not in text,
                      "workspace pane rendered before typing", timeout=20)

    def text(self):
        screen = super().text()
        if self.args.workspace_client:
            # Prompt guards are anchored to a child line. Strip the outer
            # sidebar and pane edges immediately before its prompt marker.
            return re.sub(r"^(?:[ \t]*[│|]){1,2}(?=[ \t]*›[ \t])", "", screen, flags=re.M)
        return screen


    def gui_command(self, *args, **kwargs):
        try:
            return super().gui_command(*args, **kwargs)
        except subprocess.CalledProcessError as error:
            (self.root / "cli-error.txt").write_text(error.stderr or "")
            raise


if __name__ == "__main__":
    harness.main(NativeCheck, NativeDesktopCheck)
