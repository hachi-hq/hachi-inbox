// The version this connector says (`--version`, its hello, pairing, `hosted status`): the one it was built as, so that two
// builds can be told apart (task #293: the image's CONNECTOR_VERSION build arg, `bun build --define
// HACHI_CONNECTOR_VERSION='"0.4.4+1a2b3c4"'`, hosting/image/Dockerfile); run from the sources, or built without one, the
// package's version with "-dev". The cloud compares the x.y.z (protocol MIN_CONNECTOR_VERSION).
declare const HACHI_CONNECTOR_VERSION: string | undefined;
/** Kept in step with package.json (test/cli-misc.test.ts checks it). */
export const PACKAGE_VERSION = "0.3.6";
export const CONNECTOR_VERSION: string = typeof HACHI_CONNECTOR_VERSION === "string" && HACHI_CONNECTOR_VERSION ? HACHI_CONNECTOR_VERSION : `${PACKAGE_VERSION}-dev`;
/** How the connector is installed and upgraded (connector/install.sh, served by the J-Inbox web app). */
export const UPDATE_COMMAND = "curl -fsSL https://app.hachi.im/install.sh | sh";
