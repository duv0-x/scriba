// Filtros rápidos de Folios (ADR-018): lista plana en lugar del árbol, recordada por pestaña.
(() => {
  const chips = [...document.querySelectorAll(".chips [data-f]")];
  const all = document.querySelector(".tree-all"), list = document.querySelector(".tree-filtered");
  const status = document.getElementById("folios-status");
  if (!chips.length || !all || !list) return;
  const base = document.body.dataset.base || "";
  const KEY = "scriba.folios";
  let active = "", seq = 0, timer;
  try { active = sessionStorage.getItem(KEY) || ""; } catch {}
  if (!chips.some((b) => b.dataset.f === active)) active = "";

  // La nota abierta se lee en cada carga: con la navegación parcial (ADR-009) cambia sin recargar.
  const markCurrent = () => {
    const cur = document.querySelector(".view")?.dataset.current;
    list.querySelectorAll("a[aria-current]").forEach((a) => a.removeAttribute("aria-current"));
    const a = cur && list.querySelector(`a[data-path="${CSS.escape(cur)}"]`);
    if (!a) return;
    a.setAttribute("aria-current", "page");
    // La nota abierta ya se leyó: fuera el punto de "sin leer" (el script inline solo llega al árbol).
    a.classList.remove("unread");
  };

  async function load(f, announce) {
    const id = ++seq;
    // Si el foco está dentro de la lista, se devuelve tras reemplazarla: al mismo enlace o,
    // si ya no está en el filtro, al chip activo.
    const focusPath = list.contains(document.activeElement) ? document.activeElement.dataset.path || "" : null;
    const restoreFocus = () => {
      if (focusPath === null) return;
      const a = focusPath && list.querySelector(`a[data-path="${CSS.escape(focusPath)}"]`);
      (a || chips.find((b) => b.getAttribute("aria-pressed") === "true")).focus();
    };
    const errorHtml = `<p class="folios-empty">No se pudo cargar la lista.</p>`;
    const errorStatus = () =>
      `${chips.find((b) => b.dataset.f === f).textContent}: no se pudo cargar la lista.`;
    try {
      const res = await fetch(`${base}/folios?f=${encodeURIComponent(f)}`, { headers: { Accept: "text/html" } });
      const html = res.ok ? await res.text() : errorHtml;
      if (id !== seq) return; // otro filtro llegó antes: se queda lo que había
      list.innerHTML = html;
      window.htmx?.process(list); // htmx no observa el DOM: boostear los enlaces como live.js (ADR-009)
      markCurrent();
      restoreFocus();
      if (!announce) return;
      if (!res.ok) { status.textContent = errorStatus(); return; }
      const n = list.querySelectorAll("a").length;
      const name = chips.find((b) => b.dataset.f === f).textContent;
      status.textContent = `${name}: ${n} ${n === 1 ? "nota" : "notas"}.`;
    } catch {
      // sin red: el próximo cambio o clic lo reintenta
      if (id !== seq) return;
      list.innerHTML = errorHtml;
      restoreFocus();
      if (announce) status.textContent = errorStatus();
    }
  }

  function apply(f, announce) {
    active = f;
    try { f ? sessionStorage.setItem(KEY, f) : sessionStorage.removeItem(KEY); } catch {}
    chips.forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.f === f)));
    all.hidden = !!f;
    list.hidden = !f;
    if (f) return load(f, announce);
    seq++;
    list.replaceChildren();
    if (announce) status.textContent = "Todo: árbol completo.";
  }

  chips.forEach((b) => b.addEventListener("click", () => apply(b.dataset.f, true)));
  addEventListener("scriba:changed", () => {
    if (active !== "nuevos" && active !== "editados") return;
    clearTimeout(timer);
    timer = setTimeout(() => load(active, false), 500);
  });
  document.addEventListener("htmx:after:settle", (e) => { if (active && e.target.matches?.(".view")) markCurrent(); });
  if (active) apply(active, false);
})();
