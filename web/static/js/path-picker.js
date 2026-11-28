$(function () {
    var state = { mode: 'dir', target: null, current: '', parent: '', request: 0, retryPath: '' };
    var modalEl = null;

    function ensureModal() {
        if (!modalEl) {
            $('body').append(renderTemplate('tpl-path-picker-modal'));
            modalEl = $('#path-picker-modal');
        }
        return modalEl;
    }

    function setState(icon, message, retry, spin) {
        $('#path-picker-list').empty().append(renderTemplate('tpl-path-picker-state', { icon: icon, message: message, retry: !!retry, spin: !!spin }));
    }

    function renderCrumbs(crumbs) {
        var wrap = $('#path-picker-crumbs').empty().append(renderTemplate('tpl-path-picker-crumbs', { crumbs: crumbs }));
        wrap.scrollLeft(wrap[0].scrollWidth);
    }

    function renderEntries(entries) {
        var list = $('#path-picker-list').empty();
        if (!entries.length) {
            setState('ri-folder-open-line', state.mode === 'dir' ? 'No subfolders here' : 'This folder is empty', false, false);
            return;
        }
        $.each(entries, function (index, entry) {
            var icon = entry.isDir ? 'ri-folder-3-fill' : 'ri-file-3-line';
            if (entry.isLink) {
                icon = entry.isDir ? 'ri-folder-transfer-fill' : 'ri-file-transfer-line';
            }
            list.append(renderTemplate('tpl-path-picker-row', { entry: entry, icon: icon, pick: state.mode === 'any' && entry.isDir }));
        });
    }

    function load(path) {
        var request = ++state.request;
        state.retryPath = path;
        setState('ri-loader-4-line', '', false, true);
        $.ajax({
            url: '/files/browse',
            data: { path: path, type: state.mode },
            dataType: 'json',
            cache: false
        }).done(function (response) {
            if (request !== state.request) {
                return;
            }
            state.current = response.path;
            state.parent = response.parent;
            $('#path-picker-input').val(response.path);
            $('#path-picker-up').prop('disabled', !response.parent);
            $('#path-picker-select').prop('disabled', false);
            $('#path-picker-new').prop('disabled', false);
            renderCrumbs(response.crumbs);
            renderEntries(response.entries);
        }).fail(function (xhr) {
            if (request !== state.request) {
                return;
            }
            var message = (xhr.responseJSON && xhr.responseJSON.error) || 'Failed to load this folder';
            if (!xhr.responseJSON && (xhr.status === 200 || xhr.status === 303)) {
                message = 'Your session has expired. Reload the page and sign in again';
            }
            setState('ri-error-warning-fill', message, true, false);
        });
    }

    function request(url, data, done, failed) {
        $.ajax({
            url: url,
            method: 'POST',
            data: data,
            dataType: 'json',
            headers: { 'X-Requested-With': 'XMLHttpRequest' }
        }).done(done).fail(function (xhr) {
            var message = (xhr.responseJSON && xhr.responseJSON.error) || 'The action failed';
            if (!xhr.responseJSON && (xhr.status === 200 || xhr.status === 303)) {
                message = 'Your session has expired. Reload the page and sign in again';
            }
            showToast(message, 'danger');
            if (failed) {
                failed();
            }
        });
    }

    function openCreateModal() {
        $('#path-picker-create-modal').remove();
        $('body').append(renderTemplate('tpl-path-picker-create-modal', { dir: state.current }));
        var createEl = $('#path-picker-create-modal');
        createEl.on('shown.bs.modal', function () {
            $('.modal-backdrop').last().css('z-index', 1060);
            $('#path-picker-create-input').trigger('focus');
        }).on('hidden.bs.modal', function () {
            bootstrap.Modal.getInstance(createEl[0]).dispose();
            createEl.remove();
        });
        bootstrap.Modal.getOrCreateInstance(createEl[0]).show();
    }

    function submitCreate() {
        var name = $.trim($('#path-picker-create-input').val());
        if (!name) {
            return;
        }
        var button = $('#path-picker-create-submit').prop('disabled', true);
        request('/files/create', { dir: state.current, name: name, type: 'folder' }, function () {
            bootstrap.Modal.getOrCreateInstance($('#path-picker-create-modal')[0]).hide();
            showToast('Folder created', 'success');
            load(state.current);
        }, function () {
            button.prop('disabled', false);
        });
    }

    function startRename(row) {
        var nameEl = row.find('.path-picker-row-name');
        var oldName = nameEl.text();
        var input = renderTemplate('tpl-path-picker-rename-input', { name: oldName });
        var finished = false;
        function finish(save) {
            if (finished) {
                return;
            }
            finished = true;
            var name = $.trim(input.val());
            input.replaceWith(nameEl);
            if (!save || !name || name === oldName) {
                return;
            }
            request('/files/rename', { path: row.attr('data-path'), name: name }, function () {
                showToast('Folder renamed', 'success');
                load(state.current);
            });
        }
        nameEl.replaceWith(input);
        input.on('click', function (event) {
            event.stopPropagation();
        }).on('keydown', function (event) {
            if (event.key === 'Enter') {
                event.preventDefault();
                finish(true);
            } else if (event.key === 'Escape') {
                event.preventDefault();
                event.stopPropagation();
                finish(false);
            }
        }).on('blur', function () {
            finish(false);
        });
        input.trigger('focus').trigger('select');
    }

    function choose(path) {
        if (state.target && state.target.length) {
            state.target.val(path).trigger('input').trigger('change');
        }
        bootstrap.Modal.getOrCreateInstance(modalEl[0]).hide();
    }

    $(document).on('click', '[data-path-picker]', function () {
        var button = $(this);
        var target = button.attr('data-path-target') ? $(button.attr('data-path-target')) : $();
        if (!target.length) {
            target = button.closest('.input-group').find('input').first();
        }
        state.mode = button.attr('data-path-picker') || 'dir';
        state.target = target;
        state.current = '';
        state.parent = '';
        ensureModal();
        var titles = { dir: 'Select folder', file: 'Select file', any: 'Select file or folder' };
        $('#path-picker-new').prop('disabled', true);
        $('#path-picker-label').text(titles[state.mode] || titles.dir);
        $('#path-picker-select').toggleClass('d-none', state.mode === 'file').prop('disabled', true);
        bootstrap.Modal.getOrCreateInstance(modalEl[0], { focus: false }).show();
        load($.trim(target.val()));
    });

    $(document).on('click', '#path-picker-list .path-picker-row', function (event) {
        if (!$.contains(document.documentElement, event.target) || $(event.target).closest('.path-picker-pick, .path-picker-row-actions, .path-picker-inline-input').length) {
            return;
        }
        var row = $(this);
        if (row.attr('data-dir') === '1') {
            load(row.attr('data-path'));
            return;
        }
        choose(row.attr('data-path'));
    });

    $(document).on('click', '#path-picker-list .path-picker-pick', function () {
        choose($(this).closest('.path-picker-row').attr('data-path'));
    });

    $(document).on('click', '#path-picker-crumbs .path-picker-crumb', function () {
        load($(this).attr('data-path'));
    });

    $(document).on('click', '#path-picker-up', function () {
        if (state.parent) {
            load(state.parent);
        }
    });

    $(document).on('click', '#path-picker-go', function () {
        load($.trim($('#path-picker-input').val()));
    });

    $(document).on('keydown', '#path-picker-input', function (event) {
        if (event.key === 'Enter') {
            event.preventDefault();
            load($.trim($(this).val()));
        }
    });

    $(document).on('click', '#path-picker-retry', function () {
        load(state.retryPath);
    });

    $(document).on('click', '#path-picker-select', function () {
        if (state.current) {
            choose(state.current);
        }
    });

    $(document).on('click', '#path-picker-new', openCreateModal);

    $(document).on('submit', '#path-picker-create-form', function (event) {
        event.preventDefault();
        submitCreate();
    });

    $(document).on('click', '#path-picker-list .path-picker-rename', function () {
        startRename($(this).closest('.path-picker-row'));
    });

    $(document).on('click', '#path-picker-list .path-picker-delete', function () {
        var row = $(this).closest('.path-picker-row');
        var name = row.find('.path-picker-row-name').text();
        if (!confirm('Delete the folder "' + name + '" and everything inside it?')) {
            return;
        }
        request('/files/delete', { path: row.attr('data-path') }, function () {
            showToast('Folder deleted', 'success');
            load(state.current);
        });
    });
});
