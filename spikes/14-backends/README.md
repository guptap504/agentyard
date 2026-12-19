# P14: is smolvm the right backend, and how fast is a cached start?

**Question.** When the layers an agent needs are already cached, how fast does it start, and would Apple `container` or OrbStack do better? Also: can layers be shared on disk some way other than packs (P13)?

## Starting an agent from a cached template (smolvm 1.41.4)

| | time |
|---|---|
| first VM from a pack (smolvm unpacks its disk image once) | 3.6 s |
| every later VM from that pack: create + start + first exec | **0.5 s** |
| restart of a stopped VM | 0.26 s |
| `claude --version` in the VM | 0.14 s |
| tessera's real `agentyard up`, stopped → idle and ready (daemon log) | **0.63 s** |

The 13–75 s figures in P13 are template *builds*, which happen once per new combination of layers, never per agent start.

## Layers as shared read-only folders

Claude (a single 324 MB binary) and Go (a 232 MB folder) were placed on the Mac and mounted read-only into a VM whose own disk held only Debian (`-v layers/go:/usr/local/go:ro`, `-v layers/claude:/opt/claude:ro`):

| (3 runs each) | Claude startup | cold `go build` | warm build | `go vet` |
|---|---|---|---|---|
| inside the VM's own disk | 3–4 ms | 3.29–3.35 s | 19–20 ms | 591–592 ms |
| from a shared folder (virtiofs) | 3–4 ms | 3.31–3.70 s | 19–49 ms | 590–616 ms |

No difference to speak of. That VM's own disk took 144 MB. Every agent shares one copy of each toolchain and harness version, and a new combination needs no build: it is just a different set of mounts.

## Other backends

Times measured on this Mac. Apple `container` 1.0 is installed, but its service isn't running and wasn't started (it registers launchd services). Its row comes from its source and docs ([research notes](#sources)).

| | isolation | 2nd container of an image | layers shared across images | egress allowlist | credential injection |
|---|---|---|---|---|---|
| smolvm | VM per agent | 0.5 s, 0 MB (APFS clone) | no (each pack is flattened) | built in | built in (`--credential`) |
| OrbStack | **one shared kernel** for every container | 0.1 s run, 0.05 s exec | yes (overlay2: L2 Go +202 MB, Node +14 B) | no (internal network + proxy you build) | no |
| Apple `container` | VM per container | not measured; "sub-second" claimed | no (each image is flattened to one ext4, then cloned per container) | no | no |
| Docker Sandboxes | microVM per sandbox | undocumented | undocumented | built in | built in |

- **OrbStack** is fastest and shares layers, but every agent shares one kernel. One agent escaping its container reaches every other agent and every mounted project. Its docs say not to rely on it against untrusted code.
- **Apple `container`** has the same disk model as smolvm (flatten, then clone), and no egress allowlist or credential injection: agentyard would have to build both.
- **Docker Sandboxes** matches smolvm's model but is proprietary, needs a Docker account, and would replace agentyard rather than run under it.

## Wider survey (docs and source only, nothing run)

Hosts are Mac (Apple Silicon), Linux and Windows x86_64. Speeds in this table are what each project or third parties claim; the numbers above are the only ones measured here.

| option | Mac | Linux | Windows | storage | startup |
|---|---|---|---|---|---|
| smolvm | yes | yes | yes (WHP) | packs, virtiofs | claims under 200 ms; checkpoint; `branch` (copy-on-write live children) |
| microsandbox (also libkrun) | yes | yes | yes | OCI with overlayfs read-only lowers | claims under 100 ms boot; fork, snapshot; allowlist; secrets kept out of the guest. **Beta**, nothing smolvm lacks |
| QEMU | yes | yes | yes (WHPX) | qcow2 backing chains (shared base + copy-on-write per VM) | save/load; slower boot; no secret injection |
| Apple `container` | yes | (via its Linux backend) | no | one ext4 per image | sub-second |
| Firecracker, Cloud Hypervisor | nested only | yes | no | block devices (Firecracker has no virtiofs) | snapshot restore, userfaultfd memory sharing (E2B, CodeSandbox) |
| Kata | nested only | yes | no | EROFS per layer + overlay | VM templating (shared read-only memory) |

- Only smolvm and microsandbox cover all three desktop OSes with one API.
- **Storage tricks that work everywhere:**
  - a shared read-only base (a virtiofs folder, or a read-only block file per layer) with a per-agent writable layer joined by overlayfs in the guest;
  - host copy-on-write (APFS clones, reflinks);
  - qcow2 backing files.

  Lazy pulling (nydus, overlaybd) and thin pools are Linux-only and barely help once images are cached.
- **Startup tricks:** memory forking over userfaultfd and Kata templates are Linux-only. A pool of pre-booted VMs, or a generic snapshot with per-agent settings applied after resume, works everywhere.
- **No platform lets a restored snapshot take new per-agent mounts or config.** So the snapshot has to be generic, with settings arriving afterwards, and egress enforced on the host.

## Result

Keep smolvm. It already starts a cached agent in about half a second, and it is the only free option with per-agent egress and credential injection. Get the layer sharing from shared read-only folders instead of image layers:

- **template:** OS image + base packages only, one per image (built once, about 1 min);
- **layers:** each harness version and toolchain version is a folder kept once under `~/.agentyard/layers/<name>-<version>/`, filled by one download, mounted read-only;
- **packages that can't live in a folder** (e.g. `apt install libpq-dev`) stay in a template build on top of the base, as P13's L2.

## Sources
- apple/container docs (technical-overview, networking, volumes) and apple/containerization `SnapshotManager.swift`
- docs.orbstack.dev/architecture, docs.orbstack.dev/faq
- docs.docker.com/sandboxes (security, credentials, network-access)
