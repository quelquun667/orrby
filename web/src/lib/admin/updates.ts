import type { AdminUpdates } from '#lib/api/types.ts';

/*
 * Administration > About, "Updates", as pure functions: the links to the
 * documentation at the tag of the new version, and the commands of each way
 * Orrby is installed. They repeat docs/upgrade.md ("Upgrade", "With
 * Podman") and docs/installation.md ("Binary and systemd") word for word:
 * change both together. Orrby never runs them itself (owner's decision, 2026-12-04).
 */

const REPO = 'https://github.com/quelquun667/orrby';

/** "X.Y.Z" only: anything else never goes into a link or a command. */
const RELEASE = /^(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})$/;

export function isRelease(version: string): boolean {
	return RELEASE.test(version);
}

/** A page of docs/ on GitHub, at the tag of `version` (main when it is not a release). */
export function docUrl(version: string, page: string, anchor?: string): string {
	const ref = isRelease(version) ? `v${version}` : 'main';
	return `${REPO}/blob/${ref}/docs/${page}${anchor ? `#${anchor}` : ''}`;
}

/** The processor in the archive's name: amd64 or arm64 (what the release publishes). */
export function archiveArch(arch: string): string {
	return arch === 'arm64' ? 'arm64' : 'amd64';
}

export interface UpdateStep {
	id: string;
	/** A command block to copy, or none (a step that is only a sentence). */
	command?: string;
}

/** Docker Compose: back up, set the tag if pinned, pull and restart, read the log. */
export function dockerSteps(latest: string): UpdateStep[] {
	return [
		{ id: 'backup' },
		{ id: 'tag', command: `export ORRBY_IMAGE_TAG=${latest}` },
		{ id: 'pull', command: 'docker compose pull\ndocker compose up -d' },
		{ id: 'logs', command: "docker logs orrby | grep 'database ready'" }
	];
}

/** Podman, the same image and compose file as Docker: its own commands. */
export function podmanSteps(latest: string): UpdateStep[] {
	return [
		{ id: 'backup' },
		{ id: 'tag', command: `export ORRBY_IMAGE_TAG=${latest}` },
		{ id: 'pull', command: 'podman compose pull\npodman compose up -d' },
		{ id: 'logs', command: "podman logs orrby | grep 'database ready'" }
	];
}

/** The binary with systemd: back up, download and check, replace and restart. */
export function binarySteps(latest: string, arch: string): UpdateStep[] {
	return [
		{ id: 'backup' },
		{
			id: 'download',
			command: [
				`VERSION=${latest}`,
				`ARCH=${archiveArch(arch)}`,
				'curl -fsSLO "https://github.com/quelquun667/orrby/releases/download/v${VERSION}/orrby_${VERSION}_linux_${ARCH}.tar.gz"',
				'curl -fsSLO "https://github.com/quelquun667/orrby/releases/download/v${VERSION}/checksums.txt"',
				'sha256sum --ignore-missing -c checksums.txt',
				'tar -xzf "orrby_${VERSION}_linux_${ARCH}.tar.gz" orrby'
			].join('\n')
		},
		{
			id: 'install',
			command: [
				'sudo systemctl stop orrby',
				'sudo cp /usr/local/bin/orrby /usr/local/bin/orrby.old',
				'sudo install -m 0755 orrby /usr/local/bin/orrby',
				'sudo systemctl start orrby',
				"journalctl -u orrby | grep -E 'copied before|reusing the copy|database ready'"
			].join('\n')
		}
	];
}

/** The technical names the step texts show in code font, in English and in French. */
const CODE_NAMES = /(docker-compose\.yml|ORRBY_IMAGE_TAG|\.env|database ready|latest)/;

/** A step text cut in pieces: the technical names (`code`) apart from the sentence. */
export function textParts(text: string): { text: string; code: boolean }[] {
	return text
		.split(CODE_NAMES)
		.map((piece, i) => ({ text: piece, code: i % 2 === 1 }))
		.filter((part) => part.text !== '');
}

/** The back-up page of each installation. */
export function backupUrl(install: AdminUpdates['install'], version: string): string {
	// Podman runs the same image and volume as Docker: the same page.
	return install !== 'binary'
		? docUrl(version, 'backup-restore.md')
		: docUrl(version, 'backup-restore.md', 'without-docker-binary-and-systemd');
}

/** After the switch is turned back on: read again every 3 s, 20 times at most (a minute). */
export const RECHECK_EVERY_MS = 3000;
export const RECHECK_MAX_READS = 20;

/** The notice the banner and the menu dot show, from GET /admin/about (null: none). */
export function noticeOf(
	updates: AdminUpdates | undefined
): { current: string; latest: string } | null {
	if (!updates || updates.state !== 'available') return null;
	return { current: updates.current, latest: updates.latest };
}
