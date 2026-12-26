(function () {
  "use strict";

  document.querySelectorAll(".code").forEach(function (block) {
    var btn = block.querySelector(".copy");
    if (!btn) return;
    btn.addEventListener("click", function () {
      var pre = block.querySelector("pre");
      navigator.clipboard.writeText(pre.innerText).then(function () {
        btn.textContent = "copied";
        setTimeout(function () { btn.textContent = "copy"; }, 1200);
      });
    });
  });

  var menu = document.querySelector(".menu-btn");
  if (menu) {
    menu.addEventListener("click", function () {
      var open = document.body.classList.toggle("nav-open");
      menu.setAttribute("aria-expanded", open ? "true" : "false");
    });
  }
})();
