// Reference verifier for Node.js. Pin the raw 32-byte public key independently
// of this HTTP response. Each request should use a fresh random nonce.
import { createHash, createPublicKey, verify } from "node:crypto";

export function verifyRollout(
  envelope,
  {
    publicKey,
    projectId,
    installationId,
    body,
    lastVersion = 0,
    now = Date.now(),
  },
) {
  const key = createPublicKey({
    format: "jwk",
    key: {
      kty: "OKP",
      crv: "Ed25519",
      x: Buffer.from(publicKey, "base64").toString("base64url"),
    },
  });
  const bytes = Buffer.from(envelope.signedPayload, "base64");
  if (!verify(null, bytes, key, Buffer.from(envelope.signature, "base64"))) {
    throw Error("Invalid rollout signature");
  }
  // Never read flags or releases from the unsigned display fields.
  const decision = JSON.parse(bytes.toString("utf8"));
  const digest = createHash("sha256")
    .update(installationId)
    .update("\0")
    .update(body)
    .digest("hex");
  const { snapshotVersion, evaluatedAt, expiresAt } = decision;
  if (
    decision.projectId !== projectId ||
    decision.requestHash !== digest ||
    !Number.isSafeInteger(snapshotVersion) ||
    snapshotVersion < Math.max(1, lastVersion) ||
    !Number.isSafeInteger(evaluatedAt) ||
    !Number.isSafeInteger(expiresAt) ||
    evaluatedAt > now + 60_000 ||
    expiresAt <= now ||
    expiresAt <= evaluatedAt ||
    expiresAt - evaluatedAt > 900_000 ||
    !decision.flags ||
    typeof decision.flags !== "object"
  ) {
    throw Error("Unexpected or stale rollout decision");
  }
  return decision;
}
