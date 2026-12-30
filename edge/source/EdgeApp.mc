import Toybox.Application;
import Toybox.Lang;
import Toybox.WatchUi;

class EdgeApp extends Application.AppBase {
    private var _client as Client;

    function initialize() {
        AppBase.initialize();
        _client = new Client();
    }

    function onStart(state as Dictionary?) as Void {
        _client.start();
    }

    function onStop(state as Dictionary?) as Void {
        _client.stop();
    }

    function getInitialView() as [WatchUi.Views] or [WatchUi.Views, WatchUi.InputDelegates] {
        var view = new PromptView(_client);
        return [view, new PromptDelegate(view, _client)];
    }
}
