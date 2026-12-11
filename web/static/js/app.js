// Ask for confirmation before destructive actions. Buttons opt in with
// data-confirm="message".
document.addEventListener("click", (event) => {
    const btn = event.target.closest("[data-confirm]");
    if (btn && !window.confirm(btn.dataset.confirm)) {
        event.preventDefault();
    }
});

// Select the whole value of read-only inputs such as invitation links.
document.addEventListener("focusin", (event) => {
    if (event.target.matches("input[data-select-on-focus]")) {
        event.target.select();
    }
});

// Prevent double submission of forms: disable the submit button once a
// form is submitted.
document.addEventListener("submit", (event) => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement)) return;
    form.querySelectorAll('button[type="submit"]').forEach((btn) => {
        btn.disabled = true;
    });
});
