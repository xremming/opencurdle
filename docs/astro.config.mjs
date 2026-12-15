// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import starlightLinksValidator from 'starlight-links-validator';

export default defineConfig({
	integrations: [
		starlight({
			title: 'opencurdle',
			plugins: [starlightLinksValidator()],
			description:
				'Generate self-contained OpenTofu stacks for many environments from one HCL configuration.',
			social: [
				{
					icon: 'github',
					label: 'GitHub',
					href: 'https://github.com/xremming/opencurdle',
				},
			],
			editLink: {
				baseUrl: 'https://github.com/xremming/opencurdle/edit/main/docs/',
			},
			sidebar: [
				{
					label: 'Start here',
					items: ['start-here/introduction', 'start-here/getting-started'],
				},
				{
					label: 'Concepts',
					items: [
						'concepts/envs-and-stacks',
						'concepts/layers',
						'concepts/params-labels-variables',
						'concepts/apps',
						'concepts/stack-files',
						'concepts/providers-and-secrets',
						'concepts/dependencies',
					],
				},
				{
					label: 'Guides',
					items: ['guides/adopting-and-removing', 'guides/continuous-integration'],
				},
				{
					label: 'Reference',
					items: [
						'reference/configuration',
						'reference/expressions',
						'reference/cli',
						'reference/generated-files',
					],
				},
			],
		}),
	],
});
