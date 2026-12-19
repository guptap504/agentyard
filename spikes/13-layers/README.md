# P13: layered templates

**Question.** Can a template be built in layers (OS image → base packages + harness → toolchain), each cached and reused, so Claude is installed and stored once instead of in every template?

**How.** `run.sh <dir>` builds with smolvm 1.41.4 under its own `--state-dir`, so every byte is measured and removed with the folder. Disk is the drop in `df` free space, since `du` counts APFS clones in full. The checkpoint half was run by hand; its commands are below.

## Packs (what agentyard uses today)

| step | time | pack |
|---|---|---|
| L1: debian + base packages + Claude 2.1.351 | 78 s | 239 MB |
| L2 go: `create --from l1.smolmachine --init go.sh` | **24 s** | 304 MB |
| L2 node: the same with node.sh | **13 s** | 290 MB |
| flat go (today: everything in one build) | 75 s | 303 MB |

- **Build time: layering works.** A toolchain on a cached L1 takes 13–24 s instead of 75 s, and Claude is downloaded once per harness version. Agents built from L2 packs run normally (Claude, Go and both layer markers present).
- **Storage between toolchains: no sharing.** A pack is self-contained: L2 go (304 MB) is as big as flat go (303 MB), so L1 is inside every toolchain's pack. The first VM made from a pack unpacks its storage seed: 800–860 MB, again with L1 inside.
- **Storage between agents of one template is already shared.** A second VM from the same pack costs 0 MB and starts in under a second (an APFS clone of the seed). So the duplication is per toolchain, never per agent.
- smolvm keeps seeds after their machines and packs are gone, up to a 20 GiB budget (`SMOLVM_PACK_CACHE_MAX_BYTES`). That is real disk: 3 GB after this run.

## Checkpoint store (`machine checkpoint --store`)

```
create l1m --from l1.smolmachine --net -v scripts:/b:ro; start
checkpoint l1m --host-mounts --store S -o S/l1.checkpoint          # 354 MB written, 2 s
create l2go --from S/l1.checkpoint -v scripts:/b:ro; start; exec -u root sh /b/go.sh
checkpoint l2go --host-mounts --store S -o S/go.checkpoint         # 218 MB written, 950 MB reused
(the same for node)                                                # 202 MB written, 1009 MB reused
```

- **The store does share chunks:** L1 + go + node come to 783 MB, against about 2.2 GB of seeds with packs. A toolchain takes 8–9 s on top of L1.
- **An agent can't restore one.** A live checkpoint fixes the guest as captured. A restore accepts env, workdir and labels, and it can move mounts that existed at capture. It refuses everything that makes each agent its own:
  - the workload user ("the captured workload is already running");
  - an egress policy ("captured on the TSI backend, which cannot enforce one");
  - credential bindings other than the captured ones;
  - published sockets (agentyard.sock);
  - cpus and memory;
  - new mounts.

  Without per-agent egress and credential injection there is no isolation. So checkpoints could store layers, but agents must still come from packs.
- A restore expands the checkpoint into `_restore-checkpoints`: 1.1 GB for L1, reused by later restores.

## Done

- **Adopt:** layered packs. L1 is keyed by image + base packages + harness + version, and L2 by L1 + the toolchain's init. Agents are made from L2 packs with today's create flags. This gives faster setup now; storage stays one pack + one seed per toolchain (one per agent never happens).
- **Not adopted:** checkpoints as agent bases. Storage sharing across toolchains needs smolvm to keep a pack's parent layers apart, or to seed a pack's disk as a clone of its parent's. Neither exists in 1.41.4.
- **`agentyard clean`** should count smolvm's seed cache: seeds outlive their templates.
