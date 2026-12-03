// Fails on a high or critical advisory reported by `npm audit`, except the
// ones listed in ALLOWED. Each entry says why it cannot reach a running
// Orrby and is removed as soon as a patched version exists.
import { execFileSync } from 'node:child_process';

/** @type {Record<string, string>} */
const ALLOWED = {
	// Empty since 2026-11-19: GHSA-fc5q-39xc-vjpf (picomatch) was withdrawn by
	// GitHub on 2026-11-18.
};

const BLOCKING = new Set(['high', 'critical']);

function auditJSON() {
	try {
		return execFileSync('npm', ['audit', '--json'], { encoding: 'utf8', maxBuffer: 64 << 20 });
	} catch (err) {
		// npm audit exits 1 when it finds something; the report is on stdout.
		if (err && typeof err === 'object' && 'stdout' in err && err.stdout)
			return String(err.stdout);
		throw err;
	}
}

const report = JSON.parse(auditJSON());
if (report.error) {
	console.error('npm audit failed:', report.error.summary ?? report.error);
	process.exit(1);
}

/** @type {Map<string, {severity: string, title: string, packages: Set<string>}>} */
const found = new Map();
for (const [pkg, vuln] of Object.entries(report.vulnerabilities ?? {})) {
	for (const via of vuln.via ?? []) {
		if (typeof via !== 'object' || !BLOCKING.has(via.severity)) continue;
		const id = String(via.url ?? via.source)
			.split('/')
			.pop();
		const entry = found.get(id) ?? {
			severity: via.severity,
			title: via.title,
			packages: new Set()
		};
		entry.packages.add(pkg);
		found.set(id, entry);
	}
}

let failed = false;
for (const [id, { severity, title, packages }] of found) {
	const where = [...packages].sort().join(', ');
	if (id in ALLOWED) {
		console.log(`allowed ${id} (${severity}): ${title} in ${where}; ${ALLOWED[id]}`);
		continue;
	}
	failed = true;
	console.error(`${id} (${severity}): ${title} in ${where}`);
}
for (const id of Object.keys(ALLOWED)) {
	if (!found.has(id)) {
		failed = true;
		console.error(
			`${id} is allowed but npm audit no longer reports it: remove it from ALLOWED`
		);
	}
}
if (failed) process.exit(1);
console.log(`npm audit: no high or critical advisory outside ALLOWED (${found.size} allowed)`);
