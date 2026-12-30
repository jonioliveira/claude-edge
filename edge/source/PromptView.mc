import Toybox.Graphics;
import Toybox.Lang;
import Toybox.WatchUi;

class PromptView extends WatchUi.View {
    const MARGIN = 16;
    const GAP = 10;
    const BUTTON_H = 84;

    private var _client as Client;
    private var _width as Number = 480;
    private var _height as Number = 800;

    function initialize(client as Client) {
        View.initialize();
        _client = client;
    }

    function onLayout(dc as Graphics.Dc) as Void {
        _width = dc.getWidth();
        _height = dc.getHeight();
    }

    private function buttonTop(index as Number) as Number {
        var fromBottom = _client.options.size() - index;
        return _height - MARGIN - fromBottom * (BUTTON_H + GAP) + GAP;
    }

    // Index of the button at a point, or -1.
    function hit(x as Number, y as Number) as Number {
        for (var i = 0; i < _client.options.size(); i++) {
            var top = buttonTop(i);
            if (x >= MARGIN && x < _width - MARGIN && y >= top && y < top + BUTTON_H) {
                return i;
            }
        }
        return -1;
    }

    function onUpdate(dc as Graphics.Dc) as Void {
        dc.setColor(Graphics.COLOR_BLACK, Graphics.COLOR_WHITE);
        dc.clear();

        var heading = _client.title;
        if (_client.pending > 1) {
            heading += " (1/" + _client.pending + ")";
        }
        var inner = _width - 2 * MARGIN;
        var titleH = dc.getFontHeight(Graphics.FONT_SMALL);
        dc.drawText(MARGIN, MARGIN, Graphics.FONT_SMALL,
            Graphics.fitTextToArea(heading, Graphics.FONT_SMALL, inner, titleH, true),
            Graphics.TEXT_JUSTIFY_LEFT);

        var bodyTop = MARGIN + titleH + GAP;
        new WatchUi.TextArea({
            :text => _client.body,
            :color => Graphics.COLOR_BLACK,
            :font => [Graphics.FONT_SMALL, Graphics.FONT_TINY, Graphics.FONT_XTINY],
            :locX => MARGIN,
            :locY => bodyTop,
            :width => inner,
            :height => buttonTop(0) - GAP - bodyTop
        }).draw(dc);

        var last = _client.options.size() - 1;
        for (var i = 0; i <= last; i++) {
            var top = buttonTop(i);
            dc.setColor(i == last ? Graphics.COLOR_DK_GRAY : Graphics.COLOR_DK_BLUE, Graphics.COLOR_TRANSPARENT);
            dc.fillRoundedRectangle(MARGIN, top, inner, BUTTON_H, 12);
            dc.setColor(Graphics.COLOR_WHITE, Graphics.COLOR_TRANSPARENT);
            dc.drawText(_width / 2, top + BUTTON_H / 2, Graphics.FONT_SMALL,
                Graphics.fitTextToArea(_client.options[i], Graphics.FONT_SMALL, inner - 2 * GAP, titleH, true),
                Graphics.TEXT_JUSTIFY_CENTER | Graphics.TEXT_JUSTIFY_VCENTER);
        }
    }
}

class PromptDelegate extends WatchUi.BehaviorDelegate {
    private var _view as PromptView;
    private var _client as Client;

    function initialize(view as PromptView, client as Client) {
        BehaviorDelegate.initialize();
        _view = view;
        _client = client;
    }

    function onTap(event as WatchUi.ClickEvent) as Boolean {
        var at = event.getCoordinates();
        var index = _view.hit(at[0], at[1]);
        if (index < 0) {
            return false;
        }
        _client.choose(index);
        return true;
    }
}
