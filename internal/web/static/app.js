document.addEventListener("click", (e) => {
  const b = e.target.closest("button.copy");
  if (!b) return;
  navigator.clipboard.writeText(b.dataset.copy).then(
    () => { b.textContent = "Copied"; },
    () => { b.textContent = "Copy failed"; },
  );
});
