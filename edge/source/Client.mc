import Toybox.Attention;
import Toybox.Communications;
import Toybox.Lang;
import Toybox.System;
import Toybox.Timer;
import Toybox.WatchUi;

// Polls the bridge and holds the prompt on screen.
class Client {
    const POLL_MS = 4000;
    const GUARD_MS = 800; // a prompt that just appeared cannot be tapped by accident

    var id as String = "";
    var title as String = "Claude";
    var body as String = "A ligar...";
    var options as Array<String> = [] as Array<String>;
    var pending as Number = 0;

    private var _timer as Timer.Timer = new Timer.Timer();
    private var _busy as Boolean = false;
    private var _sending as Boolean = false;
    private var _shownAt as Number = 0;

    function start() as Void {
        _timer.start(method(:poll), POLL_MS, true);
        poll();
    }

    function stop() as Void {
        _timer.stop();
    }

    function poll() as Void {
        if (_busy || _sending) {
            return;
        }
        _busy = true;
        Communications.makeWebRequest(BASE_URL + "/v1/next", null, {
            :method => Communications.HTTP_REQUEST_METHOD_GET,
            :headers => { "Authorization" => "Bearer " + TOKEN },
            :responseType => Communications.HTTP_RESPONSE_CONTENT_TYPE_JSON
        }, method(:onNext));
    }

    function onNext(code as Number, data as Dictionary or String or Null) as Void {
        _busy = false;
        if (_sending) {
            return; // stale: an answer went out after this request
        }
        if (code != 200 || !(data instanceof Dictionary)) {
            clear("Sem ligação (" + code + ")");
            return;
        }
        var newId = data["id"] as String;
        if (newId.equals("")) {
            clear("Nada à espera.");
            return;
        }
        pending = data["pending"] as Number;
        if (!newId.equals(id)) {
            id = newId;
            title = data["title"] as String;
            body = data["body"] as String;
            options = data["options"] as Array<String>;
            _shownAt = System.getTimer();
            alert();
        }
        WatchUi.requestUpdate();
    }

    function choose(index as Number) as Void {
        if (_sending || id.equals("") || System.getTimer() - _shownAt < GUARD_MS) {
            return;
        }
        _sending = true;
        var answered = id;
        clear("A enviar...");
        Communications.makeWebRequest(BASE_URL + "/v1/answer", { "id" => answered, "choice" => index }, {
            :method => Communications.HTTP_REQUEST_METHOD_POST,
            :headers => {
                "Authorization" => "Bearer " + TOKEN,
                "Content-Type" => Communications.REQUEST_CONTENT_TYPE_JSON
            },
            :responseType => Communications.HTTP_RESPONSE_CONTENT_TYPE_JSON
        }, method(:onAnswered));
    }

    function onAnswered(code as Number, data as Dictionary or String or Null) as Void {
        _sending = false;
        if (code == 200) {
            clear("Enviado.");
        } else if (code == 409) {
            clear("Já tinha sido respondido.");
        } else {
            clear("Falhou (" + code + "). A tentar de novo...");
        }
        poll(); // if the answer was lost, the prompt comes back
    }

    private function clear(message as String) as Void {
        id = "";
        title = "Claude";
        body = message;
        options = [] as Array<String>;
        pending = 0;
        WatchUi.requestUpdate();
    }

    private function alert() as Void {
        if (Attention has :playTone) {
            Attention.playTone(Attention.TONE_ALERT_HI);
        }
        if (Attention has :backlight) {
            Attention.backlight(true);
        }
    }
}
