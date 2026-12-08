// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

// The site is served by GitHub Pages at https://manab-pr.github.io/dolphin/.
// SITE and BASE let a fork or a custom domain change that without editing
// this file.
const site = process.env.SITE ?? 'https://manab-pr.github.io';
const base = process.env.BASE ?? '/dolphin';

export default defineConfig({
	site,
	base,
	trailingSlash: 'always',
	integrations: [
		starlight({
			title: 'dolphin',
			description:
				'Shared, governed engineering context for every AI agent on your team: approved knowledge in Git, notes, and context assembly over MCP.',
			logo: { src: './src/assets/logo.svg', replacesTitle: false },
			favicon: '/favicon.svg',
			social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/manab-pr/dolphin' }],
			editLink: { baseUrl: 'https://github.com/manab-pr/dolphin/edit/main/site/' },
			lastUpdated: true,
			customCss: ['./src/styles/custom.css'],
			sidebar: [
				{
					label: 'Start here',
					items: [
						{ label: 'What is dolphin?', slug: 'start/introduction' },
						{ label: 'Install', slug: 'start/install' },
						{ label: 'Quick start: on your own', slug: 'start/solo' },
						{ label: 'Quick start: for a team', slug: 'start/team' },
						{ label: 'Concepts', slug: 'start/concepts' },
					],
				},
				{
					label: 'Using dolphin',
					items: [
						{ label: 'Daily workflow', slug: 'guides/workflow' },
						{ label: 'Reviewing proposals', slug: 'guides/review' },
						{ label: 'Managing people', slug: 'guides/admin' },
						{ label: 'Local mode', slug: 'guides/local-mode' },
						{ label: 'Search by meaning', slug: 'guides/embeddings' },
						{ label: 'What not to share', slug: 'guides/data' },
						{ label: 'Troubleshooting', slug: 'guides/troubleshooting' },
					],
				},
				{
					label: 'AI agents',
					items: [
						{ label: 'Connect your agents', slug: 'agents/connect' },
						{ label: 'Set up by hand', slug: 'agents/manual' },
						{ label: 'Agent instructions', slug: 'agents/instructions' },
					],
				},
				{
					label: 'Run a hub',
					items: [
						{ label: 'Overview', slug: 'hub/overview' },
						{ label: 'Self-host with hub init', slug: 'hub/self-host' },
						{ label: 'Deploy on Kubernetes', slug: 'hub/kubernetes' },
						{ label: 'Deploy on Render', slug: 'hub/render' },
						{ label: 'Run from source', slug: 'hub/from-source' },
						{ label: 'The web page', slug: 'hub/web' },
						{ label: 'Single sign-on', slug: 'hub/sso' },
						{ label: 'Chat notifications', slug: 'hub/notifications' },
						{ label: 'Backups and recovery', slug: 'hub/backups' },
						{ label: 'Upgrading', slug: 'hub/upgrading' },
						{ label: 'Security', slug: 'hub/security' },
					],
				},
				{
					label: 'Reference',
					items: [
						{ label: 'dolphin CLI', slug: 'reference/cli' },
						{ label: 'hub commands', slug: 'reference/hub' },
						{ label: 'Configuration', slug: 'reference/configuration' },
						{ label: 'MCP tools', slug: 'reference/mcp' },
						{ label: 'REST API', slug: 'reference/rest-api' },
						{ label: 'Audit events', slug: 'reference/audit' },
						{ label: 'Knowledge repository format', slug: 'reference/repository' },
					],
				},
				{
					label: 'Project',
					items: [
						{ label: 'Architecture', slug: 'project/architecture' },
						{ label: 'Contributing', slug: 'project/contributing' },
						{ label: 'Releases', slug: 'project/releases' },
						{ label: 'FAQ', slug: 'project/faq' },
					],
				},
			],
		}),
	],
});
