import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { checkupText, s3Problem, s3ServiceFails } from '#lib/storage/checkup.ts';
import { ApiError, createHttpApi, parseError } from './client.ts';
import { createMockApi, MOCK_SETUP_CODE } from './mock.ts';
import type { CheckFinding, S3Config, SetupRequest } from './types.ts';

/*
 * What the mock and the client do for the corrections after the real run of
 * phase 3: the mock answers like the server in each case the UI relies on.
 */

const S3: S3Config = {
	endpoint: 'https://s3.example.org',
	region: 'eu-west-3',
	bucket: 'orrby-files',
	prefix: '',
	accessKey: 'AKIA-TEST',
	secretKey: 'secret-test',
	pathStyle: false
};

const request = (s3: S3Config): SetupRequest => ({
	admin: { username: 'alex', password: 'Tr0ub4dor&3xyz' },
	audience: 'personal',
	storage: { mode: 'managed', backend: 's3', s3, mounts: [] }
});

function mockWith(demoStorage?: 's3' | 's3-locked' | 's3-down') {
	let saved: string | null = null;
	return createMockApi({
		latencyMs: 0,
		...(demoStorage ? { preset: 'ready' as const, demoStorage } : {}),
		storage: { getItem: () => saved, setItem: (_key, value) => (saved = value) }
	});
}

const ids = (findings: CheckFinding[]) => findings.map((f) => f.id);

describe('setup with S3 whose test fails', () => {
	it('answers 422 storage_test_failed with the findings, and creates nothing', async () => {
		const mock = mockWith();
		const error = (await mock
			.setup(MOCK_SETUP_CODE, request({ ...S3, secretKey: 'wrong' }))
			.catch((e: unknown) => e)) as ApiError;
		expect(error).toBeInstanceOf(ApiError);
		expect(error).toMatchObject({ status: 422, code: 'storage_test_failed' });
		expect(s3Problem(error.findings ?? [])).toBe(true);
		expect((await mock.setupStatus()).done).toBe(false);
	});

	it('creates the instance when the test passes', async () => {
		const mock = mockWith();
		await mock.setup(MOCK_SETUP_CODE, request(S3));
		expect((await mock.setupStatus()).done).toBe(true);
	});

	it('reads the findings in the error body, or beside it', async () => {
		const findings = [{ id: 's3.bucket', status: 'problem', reason: 'no_bucket' }];
		const inside = await parseError(
			new Response(
				JSON.stringify({ error: { code: 'storage_test_failed', message: 'x', findings } }),
				{ status: 422 }
			)
		);
		const beside = await parseError(
			new Response(
				JSON.stringify({ error: { code: 'storage_test_failed', message: 'x' }, findings }),
				{ status: 422 }
			)
		);
		expect(inside.findings).toEqual(findings);
		expect(beside.findings).toEqual(findings);
		// Through the client, as the wizard calls it.
		const api = createHttpApi((() =>
			Promise.resolve(
				new Response(
					JSON.stringify({
						error: { code: 'storage_test_failed', message: 'x', findings }
					}),
					{ status: 422 }
				)
			)) as unknown as typeof fetch);
		await expect(api.setup('K7QM4XJ2PR8T', request(S3))).rejects.toMatchObject({
			code: 'storage_test_failed',
			findings
		});
	});
});

describe('the S3 address', () => {
	it('is a 422 when it is not a URL, like the server', async () => {
		const mock = mockWith();
		for (const endpoint of ['not a url', 'ftp://s3.example.org', 's3.example.org']) {
			await expect(
				mock.testStorage(MOCK_SETUP_CODE, { s3: { ...S3, endpoint } }),
				endpoint
			).rejects.toMatchObject({ status: 422, fields: { 's3.endpoint': 'invalid' } });
		}
	});

	it('refuses the cloud metadata addresses only: the local network is accepted', async () => {
		const mock = mockWith();
		await expect(
			mock.testStorage(MOCK_SETUP_CODE, { s3: { ...S3, endpoint: 'http://169.254.169.254' } })
		).rejects.toMatchObject({ status: 422 });
		for (const endpoint of [
			'http://minio:9000',
			'http://192.168.1.20:9000',
			'http://127.0.0.1:19100'
		]) {
			const result = await mock.testStorage(MOCK_SETUP_CODE, { s3: { ...S3, endpoint } });
			expect(result.ok, endpoint).toBe(true);
		}
	});

	it('says in its help text what is really refused', () => {
		for (const locale of ['fr', 'en']) {
			const messages = JSON.parse(
				readFileSync(new URL(`../../../messages/${locale}.json`, import.meta.url), 'utf8')
			) as Record<string, string>;
			const text = messages.err_s3_endpoint_invalid;
			expect(text, locale).toContain('169.254');
			expect(text, locale).toContain('minio:9000');
			// It must not claim that the local network is refused.
			expect(text, locale).not.toMatch(/pas une adresse locale|not a local network/);
		}
	});
});

describe('the checkup in the mock follows the server', () => {
	it('answers no_base_url, not plain_http, when Orrby has no public address', async () => {
		const mock = mockWith('s3');
		const { findings } = await mock.adminCheckup();
		expect(findings.find((f) => f.id === 'https.certificate')).toMatchObject({
			status: 'unchecked',
			reason: 'no_base_url'
		});
	});

	it('sends only the s3.keys line when the keys cannot be read', async () => {
		const mock = mockWith('s3-locked');
		const { findings } = await mock.adminCheckup();
		const s3 = findings.filter((f) => f.id.startsWith('s3.'));
		expect(s3).toEqual([{ id: 's3.keys', status: 'problem', reason: 'vault_locked' }]);
		expect(ids(findings)).not.toContain('s3.reach');
	});

	it('fails the S3 steps when the service is down, which the page shows as unreachable', async () => {
		const mock = mockWith('s3-down');
		const { findings } = await mock.adminCheckup();
		expect(findings.find((f) => f.id === 's3.reach')).toMatchObject({
			status: 'problem',
			reason: 'refused'
		});
		expect(s3ServiceFails(findings)).toBe(true);
		// The storage itself reads "ready": only the checkup tells.
		expect((await mock.adminStorage()).state).toBe('ready');
	});

	it('does not call a healthy S3 unreachable', async () => {
		const { findings } = await mockWith('s3').adminCheckup();
		expect(s3ServiceFails(findings)).toBe(false);
	});
});

describe('file routes when the storage cannot serve', () => {
	for (const demo of ['s3-locked', 's3-down'] as const) {
		it(`answer 503 storage_unavailable (${demo}), as the server does`, async () => {
			const mock = mockWith(demo);
			const { spaces } = await mock.listSpaces();
			await expect(mock.listRoot(spaces[0].id)).rejects.toMatchObject({
				status: 503,
				code: 'storage_unavailable'
			});
		});
	}

	it('serve normally when S3 is healthy', async () => {
		const mock = mockWith('s3');
		const { spaces } = await mock.listSpaces();
		await expect(mock.listRoot(spaces[0].id)).resolves.toMatchObject({ folder: null });
	});
});

describe('the proxy finding', () => {
	it('names the peer, the count and the date of the last request', () => {
		const text = checkupText({
			id: 'proxy.trusted',
			status: 'warning',
			reason: 'undeclared',
			params: { peer: '10.0.0.7', requests: 12, lastSeen: '2026-11-15T10:30:00Z' }
		});
		expect(text.text).toContain('10.0.0.7');
		expect(text.text).toMatch(/12/);
		expect(text.text).not.toMatch(/undefined|NaN|–/);
		expect(text.text).toMatch(/2026/);
		expect(text.todo).toContain('ORRBY_TRUSTED_PROXIES');
	});

	it('says "1 request" in the singular', () => {
		const text = checkupText({
			id: 'proxy.trusted',
			status: 'warning',
			reason: 'undeclared',
			params: { peer: '10.0.0.7', requests: 1, lastSeen: '2026-11-15T10:30:00Z' }
		});
		expect(text.text).toMatch(/\b1 (request|requête)\b(?!s)/);
	});
});
