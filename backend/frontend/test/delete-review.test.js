'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const { newDomPage, template } = require('./dom-page.js');

for (const decision of ['approve', 'cancel']) {
    test('the review sends one background request when you select ' + decision, async () => {
        const back = 'http://127.0.0.1:8080/Config.html';
        const body = template('delete_review.html', { SECRET: 'test', BACK: back });
        const h = newDomPage({ body, path: '/review-id' });
        const calls = [];
        h.page.fetch = async (url, opts) => {
            calls.push([url, opts.method, opts.body.get('secret'), opts.body.get('decision')]);
            return { ok: true, text: async () => 'Done.' };
        };
        const destinations = [];
        h.page.location.replace = url => destinations.push(url);
        vm.runInContext(template('delete_review.js'), h.page);

        assert.equal(h.document.querySelector('form'), null);
        const button = h.$('button[value="' + decision + '"]');
        button.click();
        button.click();
        await h.settle();
        assert.deepEqual(calls, [['/review-id', 'POST', 'test', decision]]);
        assert.equal(h.$('#omn-result pre').textContent, 'Done.');
        h.press('#omn-result button');
        assert.deepEqual(destinations, [back]);
    });
}
