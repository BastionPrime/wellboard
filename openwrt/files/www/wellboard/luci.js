'use strict';
if (window.parent !== window) {
    try { window.L = window.parent.L; } catch (_) { /* Different origin */ }
}
