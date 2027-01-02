// Everything that differs between this site and the sites of the sister projects. The rest is family/.
import { family } from './family/family.mjs';

export default {
  ...family.quota, // name, sign, colours
  sentence: 'Ask before the action: may this customer still do it?',
  repository: 'https://github.com/truvity/quota',
  branch: 'master',
  site: 'https://truvity.github.io',
  base: '/quota',
  // Whose colour fills a neighbour's part of a drawing (family/styles/tokens.css).
  neighbour: 'audit',

  // Where the pages come from (family/scripts/prepare.mjs). Paths are from this folder.
  docs: {
    source: '../docs',
    front: 'README.md', // the page that the front page replaces
    // Made from CHANGELOG.md by `just site-changelog` (hack/sitedocs).
    changelog: '../dist/changelog.md',
    menu: '../docs/.nav.yaml',
    // Not pages of the site: a link to one, and a menu line, goes to GitHub.
    leftOut: ['decisions/', 'plan.md', 'quota-block.md', 'integrating.md', 'architecture.md'],
    drawings: 'architecture',
  },
};
