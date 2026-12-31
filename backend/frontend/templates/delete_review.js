(function () {
    const review = document.getElementById('omn-review');
    const result = document.getElementById('omn-result');
    const back = result.querySelector('button');
    back.addEventListener('click', () => location.replace(back.dataset.url));

    async function decide(decision) {
        if (review.hidden) return;
        review.hidden = true;
        const status = result.querySelector('pre');
        status.textContent = 'Please wait.';
        result.hidden = false;
        back.disabled = true;
        const secret = review.querySelector('input').value;
        try {
            const response = await fetch(location.pathname, {
                method: 'POST', mode: 'same-origin', redirect: 'error',
                body: new URLSearchParams({secret, decision})
            });
            if (!response.ok) throw new Error();
            status.textContent = await response.text();
        } catch (_) {
            status.textContent = 'Cannot confirm the result. Check Config or Trash before you try again.';
        }
        back.disabled = false;
    }

    for (const button of review.querySelectorAll('button')) {
        button.addEventListener('click', () => decide(button.value));
        button.disabled = false;
    }
})();
