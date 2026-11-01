// Test support: loads the PandoR2 pi extension against a fake pi that
// records what it registers, then fires the events named in a JSON script
// the way pi's runtime would. Prints one JSON line: the MCP servers it
// registered, the handlers it set, and what each fired event returned.
// Usage: node --experimental-strip-types run_pando.mjs '<script JSON>'
//   script: {"cwd": "...", "session_id": "...", "events": [[name, event], ...]}
import ext from "../../src/opendaisugi/harness_pi/pando/index.ts";

const script = JSON.parse(process.argv[2]);
const handlers = {};
const servers = {};
const pi = {
  on(name, fn) {
    (handlers[name] ||= []).push(fn);
  },
  registerMcpServer(name, config) {
    servers[name] = config;
  },
};
ext(pi);
const ctx = {
  cwd: script.cwd,
  sessionManager: { getSessionId: () => script.session_id },
};
const results = [];
for (const [name, event] of script.events) {
  let ret = null;
  for (const fn of handlers[name] || []) {
    const r = await fn(event, ctx);
    if (r !== undefined) ret = r;
  }
  results.push([name, ret]);
}
console.log(JSON.stringify({ servers, handlers: Object.keys(handlers).sort(), results }));
