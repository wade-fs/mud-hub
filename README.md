---
title: FSMUD Hub
emoji: 🌌
colorFrom: indigo
colorTo: blue
sdk: docker
pinned: false
---

# MudHub: Multi-World MUD Engine

[English] | [正體中文](README.zh-TW.md)

---

MudHub is a high-performance MUD (Multi-User Dungeon) engine implemented in Go, combining the flexibility of traditional LPC scripting with modern Web technologies. It is not just an interpreter, but a complete virtual world server.

### 🚀 Core Features

- **Powerful LPC Interpreter**: Optimized for LPC syntax, supporting multiple inheritance, complex macros (including parameterized ones), and LPC-style array/string slicing `[start..end]`. Non-LPC elements have been removed to ensure a lean and efficient core.
- **Light Minecraft (LM) System**: A built-in sandbox world system supporting 2D canvas rendering, real-time block interaction (dig/place), and **Emoji-based World Building**. You can import complex terrains and NPC layouts directly from text strings or files. See [**LM System Guide**](docs/README-lm.md) for details.
- **Hybrid Filesystem (Hybrid FS)**: Supports embedding the entire `mudlib` into the executable for "single-file distribution," while retaining an external disk overlay mechanism for hot-reloading and development.
- **Modern Web Interface**: Built-in WebSocket-based frontend supporting clickable interactions, automatic ID tagging, and mini-map displays.
- **High-performance NPC System**: Features intelligent heartbeats (active only when players are present), multi-race attribute bonuses, and a topic-based `ask` interaction system.
- **Security Protection**: Automatic HTML Sanitization to prevent XSS attacks, along with thread-safe environment variable management.

### 🛠️ Tech Stack

- **Backend**: Go 1.26.2 (using `embed` for resource packaging)
- **Frontend**: Vanilla JS / HTML5 / CSS Grid (Terminal and UI dual modes)
- **Scripting**: LPC-like scripts (located in `/mudlib`)
- **Protocol**: WebSocket & WebRTC (Signaling server supported)

### 📦 Compilation & Build Options

The binaries embed no assets; they need `mudlib/` and `web/` on disk at run time.

| Target | Description | Binary Name |
| :--- | :--- | :--- |
| `make mud` | **Multi-world gateway**: serves every world under `mudlib/worlds/` from one process. | `mud` |
| `make mudhub` | **Single-world server**: pick the world with `-mudlib`. | `mudhub` |
| `make platformctl` | Platform account administration tool. | `platformctl` |
| `make worldctl` | World package management tool. | `worldctl` |

**Windows Support**: add the `.exe` suffix (e.g. `make mud.exe`). MinGW is not required.

**Release packages**: `make dist` produces Linux (`.tar.gz`) and Windows (`.zip`) archives with the binaries, `web/` and the world content. Extract one and run `./bin/mud` from its directory. GitHub Actions creates a release with the same command when a `v*` tag is pushed.

### 🎮 Running the Server

The unified entry point allows running any mudlib with appropriate flags.

```bash
# Option 1: Run the standard Modern MUD
./bin/fsmud -platform-auth=false   # legacy root fsmud/

# Option 2: Run the Legacy FS MUD (Requires -legacy flag for compatibility)
./bin/fs -platform-auth=false -mudlib fs -master /adm/obj/master.c -legacy

# Option 3: Run using the pure driver (Reads from disk)
./bin/mudhub -platform-auth=false -mudlib fsmud -master master.c
```

**Common Command Flags:**
- `-mudlib <path>`: Directory of the mudlib (Default: `fsmud`).
- `-master <file>`: Path to the master object (Default: `master.c`).
- `-legacy`: Enable legacy LPC compatibility (strips modifiers, standard heartbeats).
- `-port <num>`: Web interface / WebSocket port (Default: `8080`).
- `-telnet <num>`: Telnet server port for automation/legacy clients (Default: `4000`).

### 🚀 Quick Start

1. **Start Server**: `make mud && ./bin/mud -worlds mudlib/worlds -common mudlib/common -data data`
2. **Login**: Open browser to `http://localhost:8080` and register a platform account.
3. **Explore**: Follow the guide to choose your **Race** and **Nature**.

### 🔐 Platform accounts

One account for all worlds on a server, with a separate character in each. It is **on by default**; `-platform-auth=false` keeps only each world's own login. The first player no longer becomes an administrator: create admins with `platformctl` and pass `-admins`. The legacy mudlibs in the repository root need `-platform-auth=false`. See [docs/platform-accounts.md](docs/platform-accounts.md) (Traditional Chinese).

### 📦 World Repository

`worldctl` deploys a world from a Git repository as a new, derived world; it never overwrites an existing one. **Deployed worlds are trusted code with no sandbox: review them first.** See [docs/repository.md](docs/repository.md) (Traditional Chinese).

### 🌌 Federation

Servers can exchange signed messages through a hub. Receive block/allow lists and a hub allowlist are optional, and `fsnodes` lists remote servers. It is **off by default**; see [docs/federation.md](docs/federation.md) (Traditional Chinese) for setup, the security model and limits.

- **Cross-server chat**: `fs <message>`. Without federation it only reaches the worlds on this server.
- Cross-server travel (`fsgoto`) and related features were removed with the unauthenticated legacy channel and no longer work.

### 🎮 Player Interaction & UI

In MudHub, you don't need to type long names manually.
- **Look**: Type `look` to see NPCs and their IDs, e.g., `[Guild Master Edmund(edmund)]`.
- **Click**: Directly click on NPC names in the web interface to execute `look`.
- **Ask**: Use `ask <ID> <topic>`. Examples:
    - `ask edmund help`
    - `ask edmund job`
    - `ask edmund topics` (list all available topics)

### 💻 Web IDE (Online Editing)

MudHub features a built-in Web IDE for admins and wizards, allowing you to edit and save LPC scripts directly from your browser.
- **Access**: Log in with an account having `god` or `wizard` role.
- **Usage**: You can use the web ide to edit files, it supports real-time saving and instant updates.

### 📂 Directory Structure

- `/cmd`: Server entry point (fsmud).
- `/driver`: MUD engine core and Efun implementations.
- `/evaluator`: LPC script evaluator and AST processing.
- `/mudlib`: Game content (rooms, NPCs, commands, headers).
- `/web/static`: Frontend web resources.
- [**Efuns Reference**](docs/README-efuns.md): Complete list of built-in functions.
- [**LM System Guide**](docs/README-lm.md): Documentation for the Light Minecraft sandbox world.
- [**History / Changelog**](History.md): Version history and update logs.

---

## 🔗 Link
[https://wade-fs-fsmud-hub.hf.space](https://wade-fs-fsmud-hub.hf.space)

## 📜 License

This project is licensed under the MIT License.
