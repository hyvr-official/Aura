(function (window, document, $) {
    function fallbackCopy(text) {
        var area = document.createElement('textarea');
        area.value = text;
        area.setAttribute('readonly', '');
        area.style.position = 'fixed';
        area.style.top = '0';
        area.style.left = '0';
        area.style.opacity = '0';
        document.body.appendChild(area);
        area.select();
        var ok = false;
        try {
            ok = document.execCommand('copy');
        } catch (e) {
            ok = false;
        }
        document.body.removeChild(area);
        return ok;
    }

    function copyText(text) {
        return new Promise(function (resolve) {
            if (navigator.clipboard && window.isSecureContext) {
                navigator.clipboard.writeText(text).then(function () { resolve(true); }, function () { resolve(fallbackCopy(text)); });
                return;
            }
            resolve(fallbackCopy(text));
        });
    }

    function sourceText(button) {
        var target = button.data('copy-target');
        if (target) {
            var node = $(target).first();
            return node.is('input, textarea, select') ? node.val() : node.text();
        }
        return button.data('copy-text');
    }

    window.copyText = copyText;

    $(document).on('click', '.js-copy', function () {
        var text = sourceText($(this));
        if (text === undefined || text === null || text === '') {
            return;
        }
        copyText(String(text)).then(function (ok) {
            if (typeof window.showToast === 'function') {
                window.showToast(ok ? 'Copied to clipboard.' : 'Could not copy. Copy it manually.', ok ? 'success' : 'danger');
            }
        });
    });
})(window, document, jQuery);
