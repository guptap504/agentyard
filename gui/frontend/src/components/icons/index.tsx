// agentyard's own icons, for its own things: the yard, agents and their
// windows, isolation, machines, peers, messages and logins. They're in the
// logo's language: rounded-square pens, a filled pen for an agent, thin
// links between them. Plain controls (X, +, chevrons, check…) stay lucide.
//
// Each is built with lucide's createLucideIcon, so it takes the same props
// (className, size, strokeWidth…), is typed LucideIcon, and sizes from the
// same [&_svg] rules: a 24 grid, 2-unit round strokes, currentColor. Fills
// are currentColor too, so hover, active, disabled and themes apply.
import { createLucideIcon, type IconNode } from "lucide-react";

const fill = { fill: "currentColor" };

// icon names each node's key from its index, which React wants.
const icon = (name: string, node: [string, Record<string, string | number>][]) =>
  createLucideIcon(
    name,
    node.map(([tag, attrs], i) => [tag, { ...attrs, key: String(i) }]) as IconNode,
  );

// The agent: a pen with two eyes and an antenna.
export const AgentIcon = icon("Agent", [
  ["rect", { x: 3, y: 7, width: 18, height: 14, rx: 4 }],
  ["path", { d: "M12 3v4" }],
  ["path", { d: "M9 12v3M15 12v3" }],
]);

// A worker: one of an agent's throwaway clones, a task each.
export const WorkerIcon = icon("Worker", [
  ["path", { d: "M8 5V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2h-1" }],
  ["rect", { x: 2, y: 8, width: 14, height: 14, rx: 3 }],
  ["path", { d: "M6.5 13v3M11.5 13v3" }],
]);

// The lead: a filled pen that hands work to two below it.
export const LeadIcon = icon("Lead", [
  ["rect", { x: 9, y: 2, width: 6, height: 6, rx: 1.5, ...fill }],
  ["path", { d: "M12 8v4M6 12h12M6 12v4M18 12v4" }],
  ["rect", { x: 3, y: 16, width: 6, height: 6, rx: 1.5 }],
  ["rect", { x: 15, y: 16, width: 6, height: 6, rx: 1.5 }],
]);

// The yard, the home view: four pens, two with agents, linked.
export const YardIcon = icon("Yard", [
  ["rect", { x: 3, y: 3, width: 7, height: 7, rx: 1.5, ...fill }],
  ["rect", { x: 14, y: 3, width: 7, height: 7, rx: 1.5 }],
  ["rect", { x: 3, y: 14, width: 7, height: 7, rx: 1.5 }],
  ["rect", { x: 14, y: 14, width: 7, height: 7, rx: 1.5, ...fill }],
]);

// Add a project: a new pen in the yard.
export const AddProjectIcon = icon("AddProject", [
  ["rect", { x: 3, y: 3, width: 7, height: 7, rx: 1.5 }],
  ["rect", { x: 14, y: 3, width: 7, height: 7, rx: 1.5 }],
  ["rect", { x: 3, y: 14, width: 7, height: 7, rx: 1.5 }],
  ["path", { d: "M17.5 14v7M14 17.5h7" }],
]);

// Isolation in general: the agent inside its pen's walls.
export const IsolationIcon = icon("Isolation", [
  ["rect", { x: 3, y: 3, width: 18, height: 18, rx: 4 }],
  ["rect", { x: 9, y: 9, width: 6, height: 6, rx: 1, ...fill }],
]);

// A microVM (smolvm): the agent on a machine of its own, a chip with pins.
export const MicroVMIcon = icon("MicroVM", [
  ["rect", { x: 5, y: 5, width: 14, height: 14, rx: 2.5 }],
  ["rect", { x: 10, y: 10, width: 4, height: 4, rx: 0.5, ...fill }],
  ["path", { d: "M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3" }],
]);

// gVisor: the agent behind a shield, a kernel of its own in between.
export const GVisorIcon = icon("GVisor", [
  ["path", { d: "M12 2 20 5v6c0 5-3.5 8.5-8 11-4.5-2.5-8-6-8-11V5z" }],
  ["rect", { x: 10, y: 9, width: 4, height: 4, rx: 0.5, ...fill }],
]);

// A dev container: a shipping container, ribbed.
export const DevContainerIcon = icon("DevContainer", [
  ["rect", { x: 2, y: 5, width: 20, height: 14, rx: 2 }],
  ["path", { d: "M7 9v6M12 9v6M17 9v6" }],
]);

// No isolation: the agent, with only the corners of a pen.
export const UnisolatedIcon = icon("Unisolated", [
  ["path", { d: "M3 8V6a3 3 0 0 1 3-3h2M16 3h2a3 3 0 0 1 3 3v2M21 16v2a3 3 0 0 1-3 3h-2M8 21H6a3 3 0 0 1-3-3v-2" }],
  ["rect", { x: 9, y: 9, width: 6, height: 6, rx: 1, ...fill }],
]);

// A machine agents run on: a two-unit server.
export const MachineIcon = icon("Machine", [
  ["rect", { x: 3, y: 3, width: 18, height: 8, rx: 2 }],
  ["rect", { x: 3, y: 13, width: 18, height: 8, rx: 2 }],
  ["path", { d: "M7 7h3M7 17h3" }],
]);

// Add a machine: one unit, and a plus where the next goes.
export const AddMachineIcon = icon("AddMachine", [
  ["rect", { x: 3, y: 3, width: 18, height: 8, rx: 2 }],
  ["path", { d: "M7 7h3" }],
  ["path", { d: "M12 14v8M8 18h8" }],
]);

// This computer: a screen with an agent on it.
export const ThisComputerIcon = icon("ThisComputer", [
  ["rect", { x: 2, y: 3, width: 20, height: 14, rx: 2 }],
  ["path", { d: "M12 17v4M8 21h8" }],
  ["rect", { x: 10, y: 8, width: 4, height: 4, rx: 0.5, ...fill }],
]);

// A harness (Claude Code, Antigravity…): a prompt and a block cursor.
export const HarnessIcon = icon("Harness", [
  ["rect", { x: 2, y: 4, width: 20, height: 16, rx: 3 }],
  ["path", { d: "m6 9 3 3-3 3" }],
  ["rect", { x: 12, y: 10, width: 4, height: 5, rx: 0.5, ...fill }],
]);

// A shell window: a title bar, a prompt and a line.
export const ShellIcon = icon("Shell", [
  ["rect", { x: 2, y: 3, width: 20, height: 18, rx: 3 }],
  ["path", { d: "M2 8h20" }],
  ["path", { d: "m6 12 3 2.5-3 2.5M12 17h5" }],
]);

// The agent's own window: a title bar and the agent's eyes.
export const AgentWindowIcon = icon("AgentWindow", [
  ["rect", { x: 2, y: 3, width: 20, height: 18, rx: 3 }],
  ["path", { d: "M2 8h20" }],
  ["path", { d: "M9 13v3M15 13v3" }],
]);

// Peers: agents' pens linked, as in the logo's corner.
export const PeersIcon = icon("Peers", [
  ["rect", { x: 3, y: 3, width: 6, height: 6, rx: 1.5, ...fill }],
  ["path", { d: "M9 6h6M6 9v6" }],
  ["rect", { x: 15, y: 3, width: 6, height: 6, rx: 1.5 }],
  ["rect", { x: 3, y: 15, width: 6, height: 6, rx: 1.5 }],
]);

// Messages: a tray with a task dropping in.
export const MessagesIcon = icon("Messages", [
  ["path", { d: "M3 13v5a3 3 0 0 0 3 3h12a3 3 0 0 0 3-3v-5h-5l-1.5 2.5h-5L8 13z" }],
  ["rect", { x: 10, y: 3, width: 4, height: 4, rx: 0.5, ...fill }],
  ["path", { d: "M12 7v2.5" }],
]);

// A task, sent from one agent to another.
export const TaskIcon = icon("Task", [
  ["rect", { x: 2, y: 9, width: 6, height: 6, rx: 1, ...fill }],
  ["path", { d: "M11 12h10M17 8l4 4-4 4" }],
]);

// An approval: a pen with a check, a task let through.
export const ApprovalIcon = icon("Approval", [
  ["rect", { x: 3, y: 3, width: 18, height: 18, rx: 4 }],
  ["path", { d: "m8 12 3 3 5-6" }],
]);

// Activity: the log, one event a row, the latest filled.
export const ActivityIcon = icon("Activity", [
  ["rect", { x: 3, y: 3, width: 4, height: 4, rx: 0.5, ...fill }],
  ["rect", { x: 3, y: 10, width: 4, height: 4, rx: 0.5 }],
  ["rect", { x: 3, y: 17, width: 4, height: 4, rx: 0.5 }],
  ["path", { d: "M11 5h10M11 12h10M11 19h7" }],
]);

// A checkpoint to roll back to: an arrow round the agent's state.
export const CheckpointIcon = icon("Checkpoint", [
  ["path", { d: "M3 12a9 9 0 1 0 2.6-6.4L3 8" }],
  ["path", { d: "M3 3v5h5" }],
  ["rect", { x: 9.5, y: 9.5, width: 5, height: 5, rx: 1, ...fill }],
]);

// Credentials: a key with a pen for its head.
export const CredentialsIcon = icon("Credentials", [
  ["rect", { x: 2, y: 8, width: 8, height: 8, rx: 2 }],
  ["path", { d: "M10 12h11M21 12v3M17 12v4" }],
]);

// Log in: a pen with a keyhole.
export const LoginIcon = icon("Login", [
  ["rect", { x: 4, y: 3, width: 16, height: 18, rx: 4 }],
  ["circle", { cx: 12, cy: 10, r: 2 }],
  ["path", { d: "M12 12v4" }],
]);

// An update to agentyard itself: a pen with an arrow up out of it.
export const UpdateIcon = icon("Update", [
  ["rect", { x: 3, y: 3, width: 18, height: 18, rx: 4 }],
  ["path", { d: "M12 16V8M8 12l4-4 4 4" }],
]);
