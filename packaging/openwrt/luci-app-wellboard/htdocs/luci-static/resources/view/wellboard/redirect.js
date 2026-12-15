'use strict';
'require view';

return view.extend({
    render: function () {
        return E('iframe', {
            src: '/wellboard/index.html', title: 'WellBoard',
            style: 'width:100%;height:85vh;border:0'
        });
    },
    handleSaveApply: null,
    handleSave: null,
    handleReset: null
});
