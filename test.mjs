// Hooks, plugins, installer and guidance around the native binaries.
// Usage: node test.mjs <native binary>
import assert from "node:assert/strict";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { execFileSync, spawnSync } from "node:child_process";
import { createRequire } from "node:module";

assert.ok(process.argv[2], "usage: test.mjs <native binary>");
const BIN = resolve(process.argv[2]);

async function test() {
  console.log("Testing Cave Tools...\n");

  {
    console.log("Testing compact ruleset extraction:");
    const require = createRequire(import.meta.url);
    const config = require("./claude/hooks/cave-tools-config.js");
    const skill = readFileSync("./claude/skills/cave-tools/SKILL.md", "utf8");
    for (const mode of ["hint", "enforce", "strict"]) {
      const compact = config.extractCompactRuleset(skill, mode);
      assert.ok(compact, `${mode}: compact block found`);
      assert.equal(compact, config.fallbackRuleset(mode), `${mode}: fallback in sync with SKILL.md`);
      assert.equal(config.buildRuleset(mode), compact, `${mode}: buildRuleset uses compact block`);
      assert.ok(Buffer.byteLength(compact, "utf8") <= 900, `${mode}: compact ruleset <= 900 bytes`);
      assert.match(compact, /never prefix `cave-tools`\/`rtk`/, `${mode}: native shell rule`);
      assert.match(compact, /\[cave: full output/, `${mode}: archive-line rule`);
      assert.doesNotMatch(compact, /Jobs over ~2 min/, `${mode}: old blanket job rule gone`);
      assert.match(compact, new RegExp(`\\*\\*${mode}\\*\\*`), `${mode}: keeps active mode row`);
      for (const other of ["hint", "enforce", "strict"].filter((m) => m !== mode)) {
        assert.doesNotMatch(compact, new RegExp(`\\*\\*${other}\\*\\*`), `${mode}: drops ${other} row`);
      }
      assert.doesNotMatch(compact, /cave-tools-compact-(begin|end)/, `${mode}: markers stripped`);
    }
    assert.equal(config.extractCompactRuleset("# no markers here", "enforce"), null);
    assert.equal(
      config.extractCompactRuleset("<!-- cave-tools-compact-begin -->\nunterminated", "enforce"),
      null,
    );
    console.log("compact ruleset tests passed\n");
  }

  {
    console.log("Testing per-turn reminder by mode:");
    const configDir = mkdtempSync(join(tmpdir(), "cave-reminder-"));
    try {
      const runTracker = (mode) => {
        writeFileSync(join(configDir, ".cave-tools-active"), mode);
        return execFileSync(process.execPath, ["./claude/hooks/cave-tools-mode-tracker.js"], {
          input: JSON.stringify({ prompt: "hello" }),
          encoding: "utf8",
          env: { ...process.env, CLAUDE_CONFIG_DIR: configDir },
        });
      };
      const hint = JSON.parse(runTracker("hint"));
      assert.equal(hint.hookSpecificOutput.hookEventName, "UserPromptSubmit");
      assert.match(hint.hookSpecificOutput.additionalContext, /CAVE-TOOLS MODE ACTIVE \(hint\)/);
      assert.equal(runTracker("enforce"), "", "enforce: no reminder");
      assert.equal(runTracker("strict"), "", "strict: no reminder");
    } finally {
      rmSync(configDir, { recursive: true, force: true });
    }
    console.log("per-turn reminder tests passed\n");
  }

  {
    console.log("Testing usage analyzer:");
    const configDir = mkdtempSync(join(tmpdir(), "cave-usage-"));
    try {
      const projDir = join(configDir, "projects", "-work-alpha");
      mkdirSync(join(projDir, "s1", "subagents"), { recursive: true });
      const usage1 = {
        input_tokens: 10, cache_creation_input_tokens: 100, cache_read_input_tokens: 1000, output_tokens: 5,
        cache_creation: { ephemeral_1h_input_tokens: 60, ephemeral_5m_input_tokens: 40 },
      };
      const base = { sessionId: "S1", cwd: "/work/alpha" };
      const lines = [
        { ...base, type: "assistant", timestamp: "2026-10-01T00:00:00Z",
          message: { id: "msg_1", usage: usage1, content: [{ type: "tool_use", id: "tu1", name: "mcp__cave-tools__cave__read", input: {} }] } },
        // Same API response split across a second line: usage must count once.
        { ...base, type: "assistant", timestamp: "2026-10-01T00:00:01Z",
          message: { id: "msg_1", usage: usage1, content: [{ type: "tool_use", id: "tu2", name: "Bash", input: {} }] } },
        { ...base, type: "user", timestamp: "2026-10-01T00:00:02Z",
          message: { content: [{ type: "tool_result", tool_use_id: "tu1", content: "hello" }] } },
        { ...base, type: "user", timestamp: "2026-10-01T00:00:03Z",
          message: { content: [{ type: "tool_result", tool_use_id: "tu2", is_error: true,
            content: [{ type: "text", text: "abc" }, { type: "image", source: {} }] }] } },
        "{not json",
        { ...base, type: "assistant", timestamp: "2026-10-01T00:01:00Z",
          message: { id: "msg_2", usage: { input_tokens: 20, cache_creation_input_tokens: 0, cache_read_input_tokens: 2000, output_tokens: 7,
            cache_creation: { ephemeral_1h_input_tokens: 0, ephemeral_5m_input_tokens: 0 } }, content: [{ type: "text", text: "done" }] } },
      ];
      writeFileSync(join(projDir, "s1.jsonl"),
        lines.map((l) => (typeof l === "string" ? l : JSON.stringify(l))).join("\n") + "\n");
      const sub = { sessionId: "S2", cwd: "/work/beta" };
      writeFileSync(join(projDir, "s1", "subagents", "agent-a.jsonl"), [
        { ...sub, type: "assistant", timestamp: "2026-10-03T00:00:00Z",
          message: { id: "msg_3", usage: { input_tokens: 1, output_tokens: 1 },
            content: [{ type: "tool_use", id: "tu3", name: "mcp__other__thing", input: {} }] } },
        { ...sub, type: "user", timestamp: "2026-10-03T00:00:01Z",
          message: { content: [{ type: "tool_result", tool_use_id: "tu3", content: "xy" }] } },
      ].map((l) => JSON.stringify(l)).join("\n") + "\n");

      const runUsage = (...args) => JSON.parse(execFileSync(process.execPath,
        ["./scripts/analyze-usage.mjs", "--json", ...args],
        { encoding: "utf8", env: { ...process.env, CLAUDE_CONFIG_DIR: configDir } }));

      const all = runUsage();
      assert.equal(all.files, 2, "nested subagent transcript found");
      assert.equal(all.malformed_lines, 1);
      assert.equal(all.totals.requests, 3, "split message.id counted once");
      assert.equal(all.totals.input, 31);
      assert.equal(all.totals.cache_creation, 100);
      assert.equal(all.totals.cache_creation_1h, 60);
      assert.equal(all.totals.cache_creation_5m, 40);
      assert.equal(all.totals.cache_read, 3000);
      assert.equal(all.totals.output, 13);
      assert.equal(all.totals.weighted_input, 31 + 1.25 * 40 + 2 * 60 + 0.1 * 3000);
      assert.equal(all.sessions.find((s) => s.sessionId === "S1").firstRequestContext, 1110);
      assert.equal(all.fixed_overhead.median_first_request_context, (1110 + 1) / 2);
      assert.equal(all.tool_result_chars, 10);

      const tool = (r, name) => r.tools.find((t) => t.name === name);
      const read = tool(all, "cave__read");
      assert.deepEqual([read.group, read.calls, read.results, read.errors, read.total_chars, read.max_chars],
        ["cave", 1, 1, 0, 5, 5], "MCP name normalized + string content");
      const bash = tool(all, "Bash");
      assert.deepEqual([bash.group, bash.calls, bash.errors, bash.total_chars, bash.images],
        ["built-in", 1, 1, 3, 1], "array content + image + error");
      assert.equal(bash.share, 0.3);
      assert.equal(tool(all, "mcp__other__thing").group, "other-mcp");
      assert.deepEqual([all.groups.cave.calls, all.groups["built-in"].errors, all.groups["other-mcp"].total_chars], [1, 1, 2]);

      const alpha = runUsage("--project", "alpha");
      assert.equal(alpha.totals.requests, 2, "--project filters by cwd");
      assert.equal(tool(alpha, "mcp__other__thing"), undefined);
      const early = runUsage("--until", "2026-10-02");
      assert.equal(early.sessions.length, 1, "--until excludes later sessions");
      const late = runUsage("--since", "2026-10-02");
      assert.deepEqual(late.sessions.map((s) => s.sessionId), ["S2"], "--since excludes earlier sessions");
    } finally {
      rmSync(configDir, { recursive: true, force: true });
    }
    console.log("usage analyzer tests passed\n");
  }

  {
    console.log("Testing strict mode native Bash policy per host:");
    const root = mkdtempSync("/tmp/ctr-");
    writeFileSync(join(root, ".cave-tools-active"), "strict");
    const script = join(process.cwd(), "claude", "hooks", "cave-tools-redirect.sh");
    const run = (input) => spawnSync("bash", [script], {
      encoding: "utf8",
      input: JSON.stringify(input),
      env: { ...process.env, CLAUDE_CONFIG_DIR: root, CAVE_TOOLS_ALLOW_BASH: "0" },
    });
    try {
      const claude = run({ hook_event_name: "PreToolUse", tool_name: "Bash", tool_input: { command: "git status" } });
      assert.equal(claude.status, 0, claude.stderr);
      assert.doesNotMatch(claude.stdout, /deny/, "Claude strict allows native Bash (output filtered after run)");
      const grok = run({ toolName: "Bash", toolInput: { command: "git status" } });
      assert.match(grok.stdout, /deny/, "Grok strict still blocks native Bash (no output filter)");
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
    console.log("strict native Bash policy tests passed\n");
  }

  {
    console.log("Testing enforce mode lets built-in Read open session scratchpad files:");
    const root = mkdtempSync("/tmp/ctr-");
    writeFileSync(join(root, ".cave-tools-active"), "enforce");
    const script = join(process.cwd(), "claude", "hooks", "cave-tools-redirect.sh");
    const read = (file_path) => spawnSync("bash", [script], {
      encoding: "utf8",
      input: JSON.stringify({ hook_event_name: "PreToolUse", tool_name: "Read", tool_input: { file_path } }),
      env: { ...process.env, CLAUDE_CONFIG_DIR: root },
    }).stdout;
    try {
      // Artifact tool saves the live page here and requires a built-in Read before republishing.
      assert.doesNotMatch(read("/tmp/claude-1000/-home-u-proj/abc-123/scratchpad/artifact/index.html"), /deny/);
      assert.doesNotMatch(read("/var/folders/x/T/claude-501/-p/s/scratchpad/page.html"), /deny/);
      assert.match(read("/home/u/proj/src/index.ts"), /deny/, "project files still redirected");
      assert.match(read("/tmp/claude-1000/p/s/scratchpad/../../../../etc/passwd"), /deny/, "no .. escape");
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
    console.log("enforce scratchpad Read tests passed\n");
  }

  {
    console.log("Testing Claude installer wires native Bash hooks:");
    const home = mkdtempSync("/tmp/cti-");
    try {
      const env = { ...process.env, HOME: home };
      delete env.CLAUDE_CONFIG_DIR;
      delete env.XDG_CONFIG_HOME;
      const settingsPath = join(home, ".claude", "settings.json");
      const rtkGroup = { matcher: "Bash", hooks: [{ type: "command", command: "rtk hook claude" }] };
      mkdirSync(join(home, ".claude"));
      writeFileSync(settingsPath, JSON.stringify({ hooks: { PreToolUse: [rtkGroup] } }));
      const rtkPlugin = join(home, ".config", "opencode", "plugins", "rtk.ts");
      const rtkSource = "hook((e: any) =>\n  handleToolHook(e?.tool, e?.input, e.agent)\n)\n";
      mkdirSync(join(home, ".config", "opencode", "plugins"), { recursive: true });
      writeFileSync(rtkPlugin, rtkSource);
      const r = spawnSync(process.execPath, [join(process.cwd(), "scripts", "install-agent-instructions.mjs"), "--agent", "claude"], { encoding: "utf8", env });
      assert.equal(r.status, 0, r.stderr);
      const hooksDir = join(home, ".claude", "hooks");
      for (const f of ["cave-tools-bash-filter.js", "cave-tools-bash-wrap.js"]) {
        assert.ok(existsSync(join(hooksDir, f)), `${f} copied`);
      }
      const settings = JSON.parse(readFileSync(join(home, ".claude", "settings.json"), "utf8"));
      const wired = (event, script) => (settings.hooks[event] || []).some(
        (g) => g.matcher === "Bash" && (g.hooks || []).some((h) => String(h.command).includes(script)),
      );
      assert.ok(wired("PostToolUse", "cave-tools-bash-filter.js"), "PostToolUse Bash filter wired");
      assert.ok(wired("PreToolUse", "cave-tools-bash-wrap.js"), "PreToolUse Bash wrap wired (opt-in at runtime)");
      // Re-running is idempotent.
      spawnSync(process.execPath, [join(process.cwd(), "scripts", "install-agent-instructions.mjs"), "--agent", "claude"], { encoding: "utf8", env });
      const again = JSON.parse(readFileSync(join(home, ".claude", "settings.json"), "utf8"));
      const count = (again.hooks.PostToolUse || []).flatMap((g) => g.hooks || []).filter((h) => String(h.command).includes("cave-tools-bash-filter.js")).length;
      assert.equal(count, 1, "no duplicate filter hook after reinstall");

      // RTK leaves code-mode scripts alone; everything else still reaches it.
      const preCommands = () => JSON.parse(readFileSync(settingsPath, "utf8")).hooks.PreToolUse.flatMap((g) => g.hooks.map((h) => h.command));
      const shim = join(hooksDir, "cave-tools-rtk.sh");
      assert.equal(preCommands().filter((c) => c === `"${shim}"`).length, 1, "rtk hook routed through the shim once");
      assert.ok(!preCommands().includes("rtk hook claude"));
      const bin = join(home, "bin");
      mkdirSync(bin);
      writeFileSync(join(bin, "rtk"), '#!/bin/sh\necho "$*"; cat\n');
      chmodSync(join(bin, "rtk"), 0o755);
      const rtk = (id, command = "git status") => {
        const input = JSON.stringify({ tool_name: "Bash", tool_input: { command }, tool_use_id: id });
        return { input, out: spawnSync(shim, [], { encoding: "utf8", input, env: { ...env, PATH: `${bin}:${env.PATH}` } }).stdout };
      };
      for (const id of ["toolu_cc_1", "repl_1"]) assert.equal(rtk(id).out, "", `${id} not rewritten`);
      const direct = rtk("toolu_01a", 'echo \'"tool_use_id":"repl_1"\'');
      assert.equal(direct.out, "hook claude\n" + direct.input, "direct call reaches rtk unchanged");

      const script = (name) => {
        const res = spawnSync(process.execPath, [join(process.cwd(), "scripts", name), "--agent", "opencode"], { encoding: "utf8", env });
        assert.equal(res.status, 0, res.stderr);
      };
      script("install-agent-instructions.mjs");
      script("install-agent-instructions.mjs");
      assert.equal(readFileSync(rtkPlugin, "utf8"), rtkSource.replace("handleToolHook", "e?.codemode === true /* cave-tools */ ? undefined : handleToolHook"), "guard added once");
      script("remove-agent-instructions.mjs");
      assert.equal(readFileSync(rtkPlugin, "utf8"), rtkSource, "uninstall restores rtk.ts");
      const un = spawnSync(process.execPath, [join(process.cwd(), "scripts", "remove-agent-instructions.mjs"), "--agent", "claude"], { encoding: "utf8", env });
      assert.equal(un.status, 0, un.stderr);
      assert.deepEqual(preCommands(), ["rtk hook claude"], "uninstall restores the rtk hook");
      assert.equal(existsSync(shim), false);
    } finally {
      rmSync(home, { recursive: true, force: true });
    }
    console.log("Claude installer native Bash hook tests passed\n");
  }

  {
    console.log("Testing CLI bash exit codes, stderr, raw, -- separator:");
    const root = mkdtempSync("/tmp/ctb-");
    const env = { ...process.env, CAVE_TOOLS_DATA_DIR: join(root, "data"), CAVE_TOOLS_DAEMON: "0" };
    delete env.CAVE_RAW;
    const cli = (args, extra = {}) =>
      spawnSync(BIN, args, { encoding: "utf8", cwd: root, env: { ...env, ...extra } });
    try {
      let r = cli(["bash", "echo out; exit 3"]);
      assert.equal(r.status, 3, "real exit code passes through");
      assert.match(r.stdout, /out/);
      r = cli(["bash", "--timeout", "300", "sleep 5"]);
      assert.equal(r.status, 124, "timeout exits 124");
      r = cli(["bash", "kill -TERM $$"]);
      assert.equal(r.status, 143, "signal exits 128+n");
      r = cli(["bash", "echo o; echo e >&2"]);
      assert.equal(r.status, 0);
      assert.doesNotMatch(r.stdout, /stderr:/, "stderr not folded into stdout");
      assert.doesNotMatch(r.stdout, /\be\b/);
      assert.match(r.stdout, /o/);
      assert.match(r.stderr, /e/, "stderr goes to fd 2");
      r = cli(["bash", "echo token=ghp_abcdefghijklmnopqrstuvwxyz0123456789 >&2"]);
      assert.doesNotMatch(r.stderr, /ghp_abcdefghijklmnopqrstuvwxyz0123456789/, "stderr redacted");
      // -- separator: everything after is the command, flags included.
      r = cli(["bash", "--session", "s1", "--", "echo hi"]);
      assert.equal(r.status, 0, r.stderr);
      assert.equal(r.stdout.trim(), "hi");
      r = cli(["bash", "--session", "s1", "--", "echo", "--timeout"]);
      assert.equal(r.stdout.trim(), "--timeout");
      // raw: no rewriting, inherited stdio, exit code passthrough.
      r = cli(["raw", "echo x; echo y >&2; exit 4"]);
      assert.equal(r.status, 4);
      assert.equal(r.stdout, "x\n");
      assert.equal(r.stderr, "y\n");
      r = cli(["raw", "--", "printf", "%s|", "a b"]);
      assert.equal(r.stdout, "a b|");
      r = cli(["bash", "echo raw; exit 5"], { CAVE_RAW: "1" });
      assert.equal(r.status, 5);
      assert.equal(r.stdout, "raw\n", "CAVE_RAW=1 is verbatim passthrough");
      // CLI mode runs bashisms in the agent's bash/zsh, not /bin/sh (dash).
      r = cli(["bash", "[[ 1 == 1 ]] && echo bashism-ok"], { SHELL: "/bin/bash" });
      assert.equal(r.status, 0, r.stderr);
      assert.match(r.stdout, /bashism-ok/);
      r = cli(["raw", "[[ 1 == 1 ]] && echo raw-bashism-ok"], { SHELL: "/bin/bash" });
      assert.equal(r.stdout, "raw-bashism-ok\n");
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
    console.log("CLI bash passthrough tests passed\n");
  }

  {
    console.log("Testing native Bash wrap hooks (Claude + opencode):");
    const root = mkdtempSync("/tmp/ctw-");
    const bin = join(root, "bin");
    mkdirSync(bin);
    writeFileSync(join(bin, "cave-tools"), "#!/bin/sh\n");
    chmodSync(join(bin, "cave-tools"), 0o755);
    const claudeDir = join(root, "claude");
    mkdirSync(claudeDir);
    const hookPath = join(process.cwd(), "claude", "hooks", "cave-tools-bash-wrap.js");
    const env = { ...process.env, PATH: `${bin}:${process.env.PATH}`, CLAUDE_CONFIG_DIR: claudeDir, CAVE_TOOLS_WRAP_BASH: "1" };
    const hook = (toolInput, extra = {}) => {
      const r = spawnSync(process.execPath, [hookPath], {
        encoding: "utf8",
        input: JSON.stringify({ session_id: "sess-1", tool_name: "Bash", tool_input: toolInput }),
        env: { ...env, ...extra },
      });
      assert.equal(r.status, 0, r.stderr);
      return r.stdout ? JSON.parse(r.stdout) : null;
    };
    try {
      const out = hook({ command: "echo it's ok", description: "d", timeout: 5000 });
      assert.equal(out.hookSpecificOutput.hookEventName, "PreToolUse");
      assert.equal(out.hookSpecificOutput.permissionDecision, undefined, "never sets permissionDecision");
      assert.deepEqual(out.hookSpecificOutput.updatedInput, {
        command: "cave-tools bash --session sess-1 -- 'echo it'\\''s ok'",
        description: "d",
        timeout: 5000,
      });
      // The quoted command round-trips through the shell unchanged.
      const echoed = spawnSync("/bin/sh", ["-c", `printf %s ${out.hookSpecificOutput.updatedInput.command.split(" -- ")[1]}`], { encoding: "utf8" });
      assert.equal(echoed.stdout, "echo it's ok");

      const skips = [
        [{ command: "sleep 9", run_in_background: true }],
        [{ command: "cave-tools bash ls" }],
        [{ command: "rtk proxy git log" }],
        [{ command: "rtk cave-tools bash ls" }],
        [{ command: "CAVE_RAW=1 make" }],
        [{ command: "vim a.txt" }], [{ command: "git diff | less" }], [{ command: "man ls" }],
        [{ command: "ssh host" }], [{ command: "htop" }], [{ command: "docker run -it ubuntu bash" }],
        [{ command: "docker exec -ti c sh" }], [{ command: "git rebase -i HEAD~3" }], [{ command: "git add -p" }],
        [{ command: "cat <<EOF > f\nx\nEOF" }],
        [{ command: "ls" }, { CAVE_TOOLS_WRAP_BASH: "0" }],
        [{ command: "ls" }, { CAVE_TOOLS_WRAP_BASH: "" }],
        [{ command: "ls" }, { PATH: "/nonexistent" }],
      ];
      for (const [input, extra] of skips) assert.equal(hook(input, extra), null, `skip: ${input.command}`);
      writeFileSync(join(claudeDir, ".cave-tools-active"), "off");
      assert.equal(hook({ command: "ls" }), null, "mode off skips");
      writeFileSync(join(claudeDir, ".cave-tools-active"), "hint");
      assert.ok(hook({ command: "ls" }), "hint mode still wraps");
      assert.ok(hook({ command: "docker run --rm ubuntu ls" }), "non-interactive docker wraps");

      // rtk hook ordering: rtk first, then cave wraps the whole command.
      const wrapped = hook({ command: "rtk git status" }).hookSpecificOutput.updatedInput.command;
      const argv = spawnSync("/bin/sh", ["-c", `for a in ${wrapped.slice("cave-tools ".length)}; do printf '%s\\0' "$a"; done`], { encoding: "utf8" })
        .stdout.split("\0").filter(Boolean);
      assert.deepEqual(argv, ["bash", "--session", "sess-1", "--", "rtk git status"]);
      // cave first, then rtk prefixes the wrapper: hook must not re-wrap.
      const caveFirst = hook({ command: "git status" }).hookSpecificOutput.updatedInput.command;
      assert.equal(hook({ command: `rtk ${caveFirst}` }), null, "rtk-prefixed wrapper not re-wrapped");

      // opencode plugin: same rewrite in tool.execute.before (V1 hook map).
      const xdg = join(root, "xdg");
      mkdirSync(xdg);
      const pluginUrl = new URL("./src/plugins/opencode/plugin.js", import.meta.url).href;
      const oc = spawnSync(process.execPath, ["--input-type=module", "-e", `
        const { default: p } = await import(${JSON.stringify(pluginUrl)});
        const hooks = await p.server({});
        const run = async (tool, args) => { await hooks['tool.execute.before']({ tool, sessionID: 'ses_9' }, { args }); return args.command; };
        console.log(JSON.stringify([
          await run('bash', { command: 'ls -la' }),
          await run('bash', { command: 'vim x' }),
          await run('todowrite', { command: 'ls' }),
        ]));`], { encoding: "utf8", env: { ...env, XDG_CONFIG_HOME: xdg, CAVE_TOOLS_MODE: "enforce" } });
      assert.equal(oc.status, 0, oc.stderr);
      assert.deepEqual(JSON.parse(oc.stdout.trim().split("\n").pop()), [
        "cave-tools bash --session ses_9 -- 'ls -la'",
        "vim x",
        "ls",
      ]);
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
    console.log("native Bash wrap tests passed\n");
  }

  {
    console.log("Testing native Bash output filter (cave-tools filter, Claude PostToolUse, opencode):");
    const root = mkdtempSync("/tmp/ctf-");
    const bin = join(root, "bin");
    mkdirSync(bin);
    writeFileSync(join(bin, "cave-tools"), `#!/bin/sh\nexec ${JSON.stringify(BIN)} "$@"\n`);
    chmodSync(join(bin, "cave-tools"), 0o755);
    const failBin = join(root, "failbin");
    mkdirSync(failBin);
    writeFileSync(join(failBin, "cave-tools"), "#!/bin/sh\necho partial; exit 1\n");
    chmodSync(join(failBin, "cave-tools"), 0o755);
    const claudeDir = join(root, "claude");
    mkdirSync(claudeDir);
    const env = { ...process.env, PATH: `${bin}:${process.env.PATH}`, CLAUDE_CONFIG_DIR: claudeDir, CAVE_TOOLS_DATA_DIR: join(root, "data") };
    delete env.CAVE_TOOLS_FILTER_BASH;
    delete env.CAVE_TOOLS_WRAP_BASH;
    const big = Array.from({ length: 400 }, () => "same noisy line").join("\n") + "\n";
    try {
      // filter CLI: compresses, redacts stderr, never executes.
      let r = spawnSync(BIN, ["filter", "--json", "--session", "s1"], {
        encoding: "utf8", env,
        input: JSON.stringify({ command: "touch SHOULD_NOT_EXIST; make", stdout: big, stderr: "token=ghp_abcdefghijklmnopqrstuvwxyz0123456789", exitCode: 0 }),
        cwd: root,
      });
      assert.equal(r.status, 0, r.stderr);
      let out = JSON.parse(r.stdout);
      assert.ok(out.stdout.length < big.length / 4, "stdout compressed");
      assert.doesNotMatch(out.stderr, /ghp_abcdefghijklmnopqrstuvwxyz0123456789/);
      assert.equal(existsSync(join(root, "SHOULD_NOT_EXIST")), false, "filter runs nothing");
      for (const input of ["not json", JSON.stringify({ stdout: "x" })]) {
        r = spawnSync(BIN, ["filter", "--json"], { encoding: "utf8", env, input });
        assert.notEqual(r.status, 0);
        assert.equal(r.stdout, "", "no stdout on failure");
      }
      r = spawnSync(BIN, ["filter"], { encoding: "utf8", env, input: "{}" });
      assert.equal(r.status, 2, "--json required");

      // Claude PostToolUse hook.
      const hookPath = join(process.cwd(), "claude", "hooks", "cave-tools-bash-filter.js");
      const resp = (extra = {}) => ({ stdout: big, stderr: "", interrupted: false, isImage: false, noOutputExpected: false, ...extra });
      const hook = (toolResponse, command = "make", extra = {}, toolUseId = "toolu_01abc") => {
        const h = spawnSync(process.execPath, [hookPath], {
          encoding: "utf8", env: { ...env, ...extra },
          input: JSON.stringify({ session_id: "sess-1", hook_event_name: "PostToolUse", tool_name: "Bash", tool_input: { command }, tool_response: toolResponse, tool_use_id: toolUseId }),
        });
        assert.equal(h.status, 0, h.stderr);
        return h.stdout ? JSON.parse(h.stdout) : null;
      };
      const res = hook(resp({ returnCodeInterpretation: "ok" }));
      assert.equal(res.hookSpecificOutput.hookEventName, "PostToolUse");
      const upd = res.hookSpecificOutput.updatedToolOutput;
      assert.ok(upd.stdout.length < big.length / 4);
      assert.equal(upd.stderr, "");
      assert.equal(upd.interrupted, false);
      assert.equal(upd.isImage, false);
      assert.equal(upd.noOutputExpected, false);
      assert.equal(upd.returnCodeInterpretation, "ok", "other fields spread through");
      const passes = [
        [resp({ interrupted: true })],
        [resp({ isImage: true })],
        [resp({ stdout: "", backgroundTaskId: "b1" })],
        [resp({ backgroundTaskId: "b1" })],
        [resp({ persistedOutputPath: "/tmp/x" })],
        [resp(), "cave-tools bash -- 'make'"],
        [resp(), "rtk proxy make"],
        [resp({ stdout: "small\n" })],
        [resp(), "make", { CAVE_TOOLS_FILTER_BASH: "0" }],
        [resp(), "make", { PATH: `${failBin}:${process.env.PATH}` }],
        [resp(), "make", { PATH: "/nonexistent" }],
      ];
      for (const [tr, cmd, extra] of passes) assert.equal(hook(tr, cmd, extra), null, JSON.stringify([cmd, extra, Object.keys(tr)]));
      // Code-mode scripts parse the output, so it must arrive whole.
      for (const id of ["toolu_cc_5d7e", "repl_f311"]) assert.equal(hook(resp(), "make", {}, id), null, `script call ${id} passes`);
      for (const id of ["toolu_cc_5d7e", "repl_f311", "toolu_01abc"]) {
        const w = spawnSync(process.execPath, [join(process.cwd(), "claude", "hooks", "cave-tools-bash-wrap.js")], {
          encoding: "utf8", env: { ...env, CAVE_TOOLS_WRAP_BASH: "1" },
          input: JSON.stringify({ session_id: "s", tool_name: "Bash", tool_input: { command: "ls" }, tool_use_id: id }),
        });
        assert.equal(w.stdout === "", id !== "toolu_01abc", `wrap ${id}`);
      }
      writeFileSync(join(claudeDir, ".cave-tools-active"), "off");
      assert.equal(hook(resp()), null, "mode off passes");
      rmSync(join(claudeDir, ".cave-tools-active"));
      // Wrap is opt-in now: PreToolUse leaves the command alone by default.
      const wrap = spawnSync(process.execPath, [join(process.cwd(), "claude", "hooks", "cave-tools-bash-wrap.js")], {
        encoding: "utf8", env, input: JSON.stringify({ session_id: "s", tool_name: "Bash", tool_input: { command: "ls" } }),
      });
      assert.equal(wrap.stdout, "", "wrap off by default");

      // opencode: V1 tool.execute.after and V2 execute.after.
      const xdg = join(root, "xdg");
      mkdirSync(xdg);
      const pluginUrl = new URL("./src/plugins/opencode/plugin.js", import.meta.url).href;
      const oc = spawnSync(process.execPath, ["--input-type=module", "-e", `
        const { default: p } = await import(${JSON.stringify(pluginUrl)});
        const big = ${JSON.stringify(big)};
        const hooks = await p.server({});
        const v1 = async (tool, command, text) => {
          const output = { title: command, output: text, metadata: { exit: 0, output: text } };
          await hooks['tool.execute.after']({ tool, sessionID: 'ses_9', callID: 'c', args: { command } }, output);
          return output;
        };
        const meta = '<bash_metadata>\\nbash tool terminated command after exceeding timeout 1000 ms\\n</bash_metadata>';
        const a = await v1('bash', 'make', big);
        const b = await v1('bash', 'make', big + '\\n\\n' + meta);
        const c = await v1('bash', 'make', 'tiny');
        const d = await v1('read', 'make', big);
        let after = null;
        let before = null;
        let contextHook = null;
        await p.setup({
          session: {
            hook: async (name, cb) => { if (name === 'context') contextHook = cb; return { dispose() {} }; },
          },
          tool: {
            hook: async (name, cb) => { if (name === 'execute.after') after = cb; if (name === 'execute.before') before = cb; return { dispose() {} }; },
          },
        });
        const e = { status: 'completed', tool: 'shell', sessionID: 'ses_9', input: { command: 'make' }, result: { output: { exit: 0 }, content: big, metadata: { x: 1 } } };
        after(e);
        const f = { status: 'completed', tool: 'shell', input: { command: 'make', background: true }, result: { content: big } };
        after(f);
        const ptr = '\\n\\n[showing lines 319-1424 of 1424; full output saved to /home/u/.local/share/opencode/shell/abc/sh_1.out]';
        // Real opencode2 2.1.4 shell payload (captured): content is an array of
        // text parts, output is {exit, truncated, output, status}.
        const g = { tool: 'shell', sessionID: 'ses_9', agent: 'build', messageID: 'm', id: 'call_1',
          input: { command: 'rtk git log -n 200 --stat .' }, status: 'completed',
          result: { output: { exit: 0, truncated: true, output: big + ptr, status: 'completed' },
            content: [{ type: 'text', text: big + ptr }], metadata: { status: 'completed', truncated: true, exit: 0 } } };
        after(g);
        const failure = new Error('spawn failed');
        after({ status: 'error', tool: 'shell', input: { command: 'make' }, error: failure });
        const validPath = process.env.PATH;
        process.env.PATH = '/nonexistent';
        const h = { status: 'completed', tool: 'shell', input: { command: 'make' }, result: { content: big } };
        after(h);
        const healthEvent = { system: [], tools: {} };
        await contextHook(healthEvent);
        const healthPrompt = healthEvent.system.map((p) => typeof p === 'string' ? p : p.text || '').join('\\n');
        process.env.PATH = validPath;
        const recovered = { status: 'completed', tool: 'shell', input: { command: 'make' }, result: { content: big } };
        after(recovered);
        const recoveryEvent = { system: [], tools: {} };
        await contextHook(recoveryEvent);
        const recoveryPrompt = recoveryEvent.system.map((p) => typeof p === 'string' ? p : p.text || '').join('\\n');
        const w = { tool: 'shell', input: { command: 'ls' } };
        before(w);
        const s = { status: 'completed', tool: 'shell', codemode: true, input: { command: 'make' }, result: { output: { exitCode: 0, output: big }, content: [{ type: 'text', text: big }] } };
        after(s);
        process.env.CAVE_TOOLS_WRAP_BASH = '1';
        const sw = { tool: 'shell', codemode: true, input: { command: 'ls' } };
        before(sw);
        delete process.env.CAVE_TOOLS_WRAP_BASH;
        console.log(JSON.stringify({
          a: a.output.length, aMeta: a.metadata.exit, b: b.output.endsWith(meta), bLen: b.output.length,
          c: c.output, d: d.output.length, e: e.result.content.length, eMeta: e.result.metadata.x, eOut: e.result.output.exit,
          f: f.result.content.length, w: w.input.command, s: s.result.output.output.length, sText: s.result.content[0].text.length, sw: sw.input.command,
          g: g.result.content.length, gType: g.result.content[0].type, gLen: g.result.content[0].text.length,
          gMeta: g.result.metadata.truncated, gOut: g.result.output.exit,
          gPtr: g.result.content[0].text.endsWith(ptr.trim()), gOutText: g.result.output.output.length,
          gOutPtr: g.result.output.output.endsWith(ptr.trim()), gSame: g.result.output.output === g.result.content[0].text,
          errorSame: failure.message === 'spawn failed', hLen: h.result.content.length,
          health: /Native filter health: \\d+\\/\\d+ compressed, \\d+ no-op, 1 fallback/.test(healthPrompt),
          recoveredLen: recovered.result.content.length,
          recoveryClears: !recoveryPrompt.includes('Native filter health'),
        }));`], { encoding: "utf8", env: { ...env, XDG_CONFIG_HOME: xdg, CAVE_TOOLS_MODE: "enforce" } });
      assert.equal(oc.status, 0, oc.stderr);
      const o = JSON.parse(oc.stdout.trim().split("\n").pop());
      assert.ok(o.a < big.length / 4, "V1 output compressed");
      assert.equal(o.aMeta, 0, "V1 metadata untouched");
      assert.equal(o.b, true, "bash_metadata block kept");
      assert.ok(o.bLen < big.length / 2);
      assert.equal(o.c, "tiny");
      assert.equal(o.d, big.length, "non-bash untouched");
      assert.ok(o.e < big.length / 4, "V2 content compressed");
      assert.equal(o.eMeta, 1);
      assert.equal(o.eOut, 0);
      assert.equal(o.f, big.length, "V2 background untouched");
      assert.equal(o.s, big.length, "Code Mode shell output untouched");
      assert.equal(o.sText, big.length);
      assert.equal(o.sw, "ls", "Code Mode command never wrapped");
      assert.equal(o.w, "ls", "V2 wrap off by default");
      assert.equal(o.g, 1, "V2 real shape: one text part");
      assert.equal(o.gType, "text");
      assert.ok(o.gLen < big.length / 4, "V2 real shape compressed");
      assert.equal(o.gMeta, true, "V2 metadata untouched");
      assert.equal(o.gOut, 0, "V2 exit kept");
      assert.equal(o.gPtr, true, "opencode full-output pointer kept in content");
      assert.ok(o.gOutText < big.length / 4, "V2 result.output.output compressed too (model reads it)");
      assert.equal(o.gOutPtr, true, "pointer kept in output.output");
      assert.equal(o.gSame, true, "content and output.output agree");
      assert.equal(o.errorSame, true, "V2 execution failures expose no mutable shell result");
      assert.equal(o.hLen, big.length, "filter fallback preserves original output");
      assert.equal(o.health, true, "fallback surfaces bounded process-local health metrics");
      assert.ok(o.recoveredLen < big.length / 4, "filter recovers on later success");
      assert.equal(o.recoveryClears, true, "successful retry clears fallback guidance");
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
    console.log("native Bash filter tests passed\n");
  }

  {
    console.log("Testing agent instruction sources for shell integration:");
    const sources = [
      "claude/skills/cave-tools/SKILL.md", "rules/cave-tools-kiro.md", "rules/cave-tools-hermes.md",
      "scripts/install-agent-instructions.mjs", "src/plugins/opencode/plugin.js",
      "AGENTS.md", "README.md", "rules/cave-discipline.md", "src/plugins/opencode/commands/cave-tools.md", "go/internal/cli/cli.go",
      "go/internal/tools/bash/bash.go", "go/internal/tools/bashstart/bash_start.go",
      "claude/hooks/cave-tools-recover.js",
    ];
    for (const f of sources) {
      const text = readFileSync(join(process.cwd(), f), "utf8");
      assert.doesNotMatch(text, /exceed ~2-3min|Jobs over ~2 min|Commands >2-3min|over ~2 min/, `${f}: stale blanket long-job rule`);
      assert.doesNotMatch(text, /native (?:Bash|shell)(?:\/shell)? is fine|cave__bash` also works|Use `cave__bash` instead of the built-in shell|read\/grep\/glob\/bash/, `${f}: stale shell routing rule`);
    }
    const { renderGuidance } = await import("./scripts/guidance-profiles.mjs");
    const genericGuidance = renderGuidance("generic");
    const opencodeGuidance = renderGuidance("opencode");
    assert.match(genericGuidance, /unfiltered native/, "no-hook hosts told native output is unfiltered");
    assert.match(opencodeGuidance, /native shell default/, "opencode block makes native shell default");
    assert.match(opencodeGuidance, /RTK\/failure: `cave__bash`/, "opencode block keeps failure fallback");
    assert.doesNotMatch(opencodeGuidance, /CAVE_TOOLS_WRAP_BASH=1/, "no confusing wrap suggestion");
    console.log("agent instruction tests passed\n");
  }

  console.log("All tests passed!");
}

test().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
