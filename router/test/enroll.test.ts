// files-api.md §12 and auth.md §11 for an own machine: enrollment codes, POST /v1/enroll (single use, re-enrolment keeps
// the device and revokes its old token) and device revocation closing the device's socket with 4401.
import { describe, expect, it } from "vitest";
import { bootstrap, call, device, fails, ok, type Deployment, type Json } from "./helpers/client.ts";

const INFO = { appVersion: "0.1.0", os: "linux", arch: "amd64" };
let dep: Deployment;

describe("own machine enrollment", () => {
  let machineId: string;
  let token: string;

  it("enrolls with the bootstrap's enrollment code once", async () => {
    dep = await bootstrap("own");
    const code = dep.machine.enrollmentCode;
    expect(code).toMatch(/^lfe_/);
    // auth.md §3: wrong codes, malformed ones included, are `401 code_invalid` with no distinction.
    await fails(call("POST", "/v1/enroll", {}, { code: "lfe_short", ...INFO }), 401, "code_invalid");
    await fails(call("POST", "/v1/enroll", {}, { code: 42, ...INFO }), 422, "invalid_request");
    const r = await ok(call("POST", "/v1/enroll", {}, { code, ...INFO }), 201);
    expect(r.deploymentId).toBe(dep.deploymentId);
    expect(r.device.kind).toBe("machine");
    machineId = r.device.deviceId;
    token = r.token;
    await fails(call("POST", "/v1/enroll", {}, { code, ...INFO }), 401, "code_invalid");
    const { peer, welcome } = await device(token, "machine");
    expect(welcome.type).toBe("welcome");
    peer.close();
  });

  it("re-enrolls the same machine device with a new code and revokes the old token", async () => {
    await fails(call("POST", "/v1/enrollment-codes", { token: dep.laptop.token }, { kind: "machine", name: "box" }), 403, "forbidden");
    const fresh = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "box" }), 201);
    const r = await ok(call("POST", "/v1/enroll", {}, { code: fresh.code, ...INFO }), 201);
    expect(r.device.deviceId).toBe(machineId);
    // Not `revoked`: the device lives on, and that word makes a machine take its values out (values.md §6.4, D-546).
    expect((await fails(call("GET", "/v1/status", { token }), 401, "unauthorized")).details).toBeUndefined();
    token = r.token;
    await ok(call("GET", "/v1/status", { token }));
  });

  it("revokes a device: its socket closes with 4401 and its token stops working", async () => {
    const { peer } = await device(token, "machine");
    await ok(call("DELETE", `/v1/devices/${machineId}`, { token: dep.admin.token }), 204);
    expect((await peer.waitClosed()).code).toBe(4401);
    expect((await fails(call("GET", "/v1/status", { token }), 401, "unauthorized")).details).toEqual({ reason: "revoked" });
    const listed = await ok(call("GET", "/v1/devices", { token: dep.admin.token }));
    const m = (listed.devices as Json[]).find((d) => d.deviceId === machineId);
    expect(m?.revokedAt ?? null).not.toBeNull();
  });
});
