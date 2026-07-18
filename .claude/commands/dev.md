# /dev

Start the installer in development mode (prompt-driven wizard by default).

```bash
deno task dev
```

To opt into the deno_tui screen instead (known rendering bugs, no bucket/key admin — only for work on `src/tui/`):

```bash
GARAGE_USE_TUI=1 deno task dev
```

Logs are written to `garage-installer.log` in the working directory. Tail it in another terminal for real-time debug output:

```bash
tail -f garage-installer.log
```
