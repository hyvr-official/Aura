(function (global) {
    var engine = new liquidjs.Liquid({
        outputDelimiterLeft: '[[',
        outputDelimiterRight: ']]',
        tagDelimiterLeft: '[%',
        tagDelimiterRight: '%]',
        outputEscape: 'escape'
    });

    global.renderTemplate = function (id, data) {
        var source = document.getElementById(id).innerHTML;
        return $($.parseHTML($.trim(engine.parseAndRenderSync(source, data || {}))));
    };
}(window));
