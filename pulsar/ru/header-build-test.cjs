const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const github = 'https://github.com/mpakfm/aboard';
const docs = github + '/blob/main/pulsar/README.md';

for (const [lang, label] of [['ru', 'документации'], ['en', 'docs']]) {
  test(`${lang}: the header and keyboard help link to the fork`, () => {
    const js = fs.readFileSync(path.join(__dirname, '../sound', lang + '.js'), 'utf8');
    assert.ok(js.includes(`"${github}"`));
    assert.ok(js.includes(`href:"${docs}",target:"_blank",rel:"noopener noreferrer",children:"${label}"`));
    assert.equal(js.split(docs).length - 1, 2, 'documentation must appear in both places');
    assert.ok(!js.includes('https://docs.comeaboard.dev'));
  });
}
