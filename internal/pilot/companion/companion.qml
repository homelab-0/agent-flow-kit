//@ pragma ShellId afk-pilot-companion
// The Pilot panel. It only draws what AFK sends. No command opens it yet.
// Session text goes into PlainText items only, never into markup, a URL or
// code. ESC's pictures are data URLs that AFK makes from its own sprites. The
// buttons send fixed words. Answers add the number of the question, and Start
// that of the terms it accepts.
import QtQuick
import Quickshell
import Quickshell.Io
import Quickshell.Wayland

ShellRoot {
    id: root

    property var frames: ({})
    property var view: ({ state: "Ready", microphone: "", scope: "", transcript: "", detail: "", route: "", approval: "", level: 0, active: false, muted: false, working: false })
    property bool ready: false
    property bool collapsed: false
    property var home: null
    property bool reopening: false
    property int ask: 0
    property int turn: 0 // counts the changes of the question or its text
    property bool whole: false // this exact approval can be allowed
    property string order: "" // the approval in ASCII, if its normal layout can mislead
    readonly property bool both: order !== ""
    property bool armed: false // that was a moment ago, so it can be declined
    property bool seen: false // the approval has been drawn since it last changed
    property bool swapped: false // its first frame has gone to the compositor
    property int prepared: 0 // frames begun, see drew
    property int synced: 0 // those known to have a copy of the panel
    property int needed: 1 // the first with the present question and surface
    property bool drawn: false // the present surface has been on screen
    property bool opened: false // any surface has
    property int surface: 0 // changes whenever the surface goes away
    property int losses: 0 // drawn surfaces lost without a steady one between
    property int mutes: 0 // counts the changes between muted and not
    property int offer: 0 // the number of the terms that Start accepts
    property bool offerWhole: false // AFK can take that Start
    property int accepted: 0 // the last offer that Start was pressed for
    property int terms: 0 // counts whatever makes the terms unread
    property bool termsArmed: false // the terms have been readable for a moment
    property bool termsSeen: false // the terms have been drawn as they are now
    property bool termsSwapped: false // their first frame has gone to the compositor
    property int termsNeeded: 1 // the first frame with the present terms and surface
    property int reading: 0 // counts whatever means that Allow has to wait again
    property real readTo: 0 // the approval has been drawn from its top to here
    property bool readSeen: false // all of it has, and its end still is
    property bool readArmed: false // its end has been in view for a moment
    property bool lookSwapped: false // the first frame of this look has gone out
    property int lookNeeded: 1 // the first frame that counts for this look
    property real lookTop: 0 // what every frame since this look began has in view
    property real lookEnd: Infinity
    readonly property int strip: 40 // more than the height of a line
    property real level: 0
    property double since: Date.now()
    property double now: Date.now()
    readonly property bool live: view.active || view.state === "Starting"
    readonly property bool idle: !live && view.approval === ""
    readonly property bool small: collapsed && live
    // Until AFK makes a new offer. Each one can be accepted only once, and AFK
    // makes another after a start that failed, even if the state is the same.
    readonly property bool starting: accepted > 0 && accepted === offer
    // Only Retry can do without a microphone, and then it just looks for one.
    readonly property bool offered: offerWhole && offer > 0 && idle && !view.working && view.scope !== "" && (view.state === "Unavailable" || view.state === "Ready" && view.microphone !== "")
    // All of the terms are in view, on a surface that has room for them and
    // fits the screen.
    readonly property bool readable: offered && agreement.visible && body.contentY <= agreement.y + 0.5 && body.contentY + body.height >= agreement.y + agreement.height - 0.5 && sheet.height >= column.height + 27 && !!panel.screen && sheet.height + panel.margins.bottom <= panel.screen.height
    readonly property bool canStart: termsArmed && readable && !starting
    readonly property string startNote: {
        const verb = view.state === "Unavailable" ? "Retry" : "Start";
        if (starting)
            return "Sent. Waiting for AFK.";
        if (!offered) {
            if (view.scope === "")
                return verb + " is off because there are no session terms to read.";
            if (view.microphone === "" && verb === "Start")
                return "Start is off because no microphone is selected.";
            return verb + " is off because these terms cannot be accepted here.";
        }
        if (body.contentY > agreement.y + 0.5)
            return "Scroll up. " + verb + " needs all the terms in view.";
        if (!readable)
            return verb + " is off because the terms do not fit on this screen.";
        if (view.microphone === "")
            return "Retry only looks for a microphone. It does not start listening.";
        return termsArmed ? verb + " accepts the terms above." : "Read the terms above before you press " + verb + ".";
    }

    // Scrolling, a smaller screen or a question can hide some of the terms.
    onReadableChanged: {
        unreadTerms();
        redraw();
    }

    // The surface has room for the whole panel and fits the screen, so all that
    // the question's own scroll area shows is on it.
    readonly property bool fits: sheet.height >= column.height + 27 && !!panel.screen && sheet.height + panel.margins.bottom <= panel.screen.height
    readonly property bool atEnd: fits && !more.below
    readonly property string readNote: {
        if (!whole)
            return "This cannot be approved here.";
        if (!fits)
            return "Allow is off because this does not fit on the screen.";
        if (question.contentY > readTo)
            return "Some text was skipped. Allow needs all of it shown.";
        return more.below ? "Scroll to the end to allow." : "End of request.";
    }
    // A question that does not scroll has no note, so when the screen has no
    // room for the panel the reason takes the place of the title. It goes by
    // the screen too, because fits is also off until a new size is on screen.
    // Only what is visible may use this: a size could change fits, and so this.
    readonly property bool cramped: whole && !fits && !more.scrolls && !!panel.screen && column.height + 28 + panel.margins.bottom > panel.screen.height
    // The question for a screen reader, which can read it without scrolling.
    readonly property string request: both ? normal.text + "\n" + view.approval + "\n" + exact.text + "\n" + order : view.approval

    onFitsChanged: redraw()
    onAtEndChanged: waitAgain()
    onOrderChanged: unreadText()
    onSurfaceChanged: unreadText()
    onTurnChanged: {
        unreadText();
        // A flick or a drag of the old question must not move the new one.
        // Without its grab the pointer has to be pressed again.
        question.cancelFlick();
        question.enabled = false;
        question.enabled = true;
    }

    readonly property color panelColor: "#171e28"
    readonly property color well: "#10151d"
    readonly property color ink: "#f2f6fa"
    readonly property color sub: "#abb8ca"
    readonly property color line: "#303b4b"
    readonly property color accent: "#79efd1"
    readonly property color warn: "#ffad96"
    readonly property color tone: view.state === "Unavailable" || view.state === "Interrupted" ? warn : live && !view.muted ? accent : sub

    // Stay on one screen while it exists.
    function findHome() {
        const screens = Quickshell.screens;
        if (!screens.includes(home))
            home = screens.length ? screens[0] : null;
    }
    Component.onCompleted: findHome()
    Connections {
        target: Quickshell
        function onScreensChanged() {
            root.findHome();
        }
    }
    Timer {
        id: reopen
        interval: 100
        onTriggered: {
            root.findHome();
            panel.visible = Qt.binding(() => root.ready && root.home !== null && !root.reopening);
            root.reopening = false;
        }
    }

    // The surface is hidden or closed, and Stop with it. If no other one is
    // drawn soon the panel ends, which ends the session. Surfaces that close
    // before they are drawn don't extend the time, and only a few that were
    // drawn can follow each other.
    function lost() {
        surface++;
        unread();
        steady.stop();
        if (drawn)
            losses++;
        drawn = false;
        if (!opened)
            return; // AFK limits the time to open
        if (losses > 5)
            fail("The panel kept losing its screen");
        else if (!recovery.running)
            recovery.start();
    }

    // A frame was swapped. A window counts as visible before that, even if
    // the compositor never shows it.
    //
    // This signal can come late from Qt's drawing thread, for a frame from
    // before the last change. So frames are counted as they begin, which this
    // thread hears at once. It then waits while Qt copies the panel. The signals
    // for copies and swaps come in order: a swap after a needed copy shows it.
    function drew() {
        if (!panel.backingWindowVisible)
            return;
        if (synced < needed) {
            redraw(); // Qt can skip a copy
            return;
        }
        if (!drawn) {
            drawn = true;
            opened = true;
            recovery.stop();
            steady.restart();
            send("shown");
        }
        if (seen || view.approval === "")
            return;
        if (swapped) {
            seen = true;
            arm.restart();
        } else {
            // On Wayland Qt begins another frame only when the compositor is
            // ready for it, so not while it holds this one back.
            swapped = true;
            needed = prepared + 1;
            redraw();
        }
    }

    function redraw() {
        sheet.Window.window?.update();
    }

    // Only frames that begin after this count.
    function unread() {
        needed = prepared + 1;
        swapped = false;
        seen = false;
        armed = false;
        unreadTerms();
    }

    // drew, for the terms. Both frames must begin with all of them in view.
    function drewTerms() {
        if (!panel.backingWindowVisible || !readable || termsSeen)
            return;
        if (synced < termsNeeded) {
            redraw();
            return;
        }
        if (termsSwapped) {
            termsSeen = true;
            termsArm.restart();
        } else {
            termsSwapped = true;
            termsNeeded = prepared + 1;
            redraw();
        }
    }

    // A press that is held by now no longer counts either.
    function unreadTerms() {
        terms++;
        termsNeeded = prepared + 1;
        termsSwapped = false;
        termsSeen = false;
        termsArmed = false;
    }

    // Allow needs the whole question to have been drawn, from its top to its end
    // without a gap. That says what was drawn, not that anyone read it.
    //
    // It goes by looks of two frames each, as in drew. A look counts only what
    // all its frames have in view, because a swap does not say which frame it
    // was. If that joins what has been drawn before, readTo moves down. A jump,
    // or scrolling too fast, leaves a gap. Then nothing counts until the view is
    // back at readTo.
    function drewText() {
        if (!panel.backingWindowVisible || view.approval === "" || readSeen)
            return;
        if (synced < lookNeeded) {
            redraw();
            return;
        }
        if (!lookSwapped) {
            lookSwapped = true;
            lookNeeded = prepared + 1;
            redraw();
            return;
        }
        if (lookTop <= readTo) {
            if (lookEnd >= question.contentHeight - 2) {
                readTo = question.contentHeight;
                readSeen = true;
                readArm.restart();
                return;
            }
            // A line that is cut off at the bottom has to be shown again.
            readTo = Math.max(readTo, lookEnd - strip);
        }
        lookAgain();
        // Without this a view at rest would get no more frames. It ends as soon
        // as there is nothing new in view.
        if (fits && question.contentY <= readTo && (atEnd || question.contentY + question.height - strip > readTo))
            redraw();
    }

    // A frame begins with the question where it is now.
    function look() {
        lookTop = Math.max(lookTop, question.contentY);
        lookEnd = fits ? Math.min(lookEnd, question.contentY + question.height) : 0;
    }

    function lookAgain() {
        lookNeeded = prepared + 1;
        lookSwapped = false;
        lookTop = 0;
        lookEnd = Infinity;
    }

    // The end came into view or left it. A press that is held by now no longer
    // counts either.
    function waitAgain() {
        reading++;
        readSeen = false;
        readArmed = false;
        lookAgain();
    }

    function unreadText() {
        readTo = 0;
        waitAgain();
    }

    // AFK reports the logged reason. Never send "quit" here: that is a choice.
    function fail(reason) {
        console.error(reason);
        Qt.exit(1);
    }

    function send(word) {
        link.write(word + "\n");
        link.flush();
    }

    function receive(line) {
        const message = JSON.parse(line);
        if (message.frames)
            frames = message.frames;
        if (!message.view)
            return;
        const next = message.view;
        if (next.state !== view.state || next.active !== view.active) {
            since = Date.now();
            now = since;
        }
        if (!next.active)
            collapsed = false;
        if (next.transcript !== view.transcript)
            body.contentY = 0;
        const start = message.consent;
        if (start.id !== offer || start.whole !== offerWhole || next.state !== view.state || next.scope !== view.scope || next.microphone !== view.microphone) {
            unreadTerms();
            redraw(); // the same words under a new number may need no new frame
        }
        if (start.id !== offer)
            body.contentY = 0;
        offer = start.id;
        offerWhole = start.whole;
        if (next.muted !== view.muted) {
            mutes++;
            muteGuard.restart();
        }
        if (message.ask !== ask || next.approval !== view.approval) {
            turn++;
            unread();
            redraw(); // the same words under a new number may need no new frame
        }
        if (message.ask !== ask)
            question.contentY = 0;
        ask = message.ask;
        whole = message.whole;
        order = message.order;
        view = next;
        // Rise at once, fall smoothly.
        level = Math.max(next.level, level * 0.75);
        stale.restart();
        ready = true;
    }

    // ESC's pose for this state. It looks at a pointer over the panel.
    function pose() {
        const t = Math.max(0, now - since);
        const step = Math.floor(t / 1000);
        const look = gaze.hovered ? (Math.abs(gaze.point.position.x - esc.x - esc.width / 2) < 20 ? "ahead" : gaze.point.position.x < esc.x + esc.width / 2 ? "left" : "right") : "";
        const blink = t % 4200 > 4050;
        switch (view.state) {
        case "Starting":
            return t < 400 ? "wake" : t < 1000 ? "stretch" : step % 2 ? "right" : "left";
        case "Working":
            return "walk" + Math.floor(t / 145) % 16;
        case "Thinking":
            return look || (Math.floor(t / 800) % 2 ? "right" : "left");
        case "Speaking":
            return "talk" + Math.floor(t / 220) % 2;
        case "Interrupted":
            return t < 1500 ? "wide" : look || "ahead";
        case "Unavailable":
            return "peek";
        }
        if (view.working)
            return "walk" + Math.floor(t / 145) % 16;
        if (view.active && view.muted)
            return "rest";
        if (view.state === "Hearing")
            return "happy";
        if (view.active)
            return blink ? "blink" : look || "ahead";
        return gaze.hovered ? "peek" : "sleep" + step % 8;
    }

    Socket {
        id: link
        path: Quickshell.env("AFK_COMPANION_SOCKET")
        connected: true
        parser: SplitParser {
            onRead: line => root.receive(line)
        }
        onError: Qt.exit(1)
        onConnectionStateChanged: if (!connected) Qt.quit()
    }

    Timer {
        interval: 50
        repeat: true
        running: root.ready
        onTriggered: root.now = Date.now()
    }
    // Never leave an old level on screen looking live.
    Timer {
        id: stale
        interval: 500
        onTriggered: root.level = 0
    }
    // Starts when the question has been drawn.
    Timer {
        id: arm
        interval: 600
        onTriggered: root.armed = root.seen
    }
    // Starts when the terms have been drawn.
    Timer {
        id: termsArm
        interval: 600
        onTriggered: root.termsArmed = root.termsSeen
    }
    // Starts when the end of the question has been drawn, after all the rest.
    Timer {
        id: readArm
        interval: 600
        onTriggered: root.readArmed = root.readSeen
    }
    // Starts when the microphone closes or opens, not when the button is pressed.
    Timer {
        id: muteGuard
        interval: 600
    }
    Timer {
        id: recovery
        interval: 3000
        onTriggered: root.fail("The panel lost its screen")
    }
    Timer {
        id: steady
        interval: 10000
        onTriggered: root.losses = 0
    }

    component Label: Text {
        textFormat: Text.PlainText
        color: root.sub
        font.family: "sans-serif"
        font.pixelSize: 13
    }

    component Action: Rectangle {
        id: button
        property string word
        property string label
        property color hue: root.ink
        property bool filled: false
        // A click only counts if this is still what it was when the pointer
        // went down. The panel can change while the button is held.
        property int subject: 0
        signal pressed

        height: 36
        radius: 10
        opacity: enabled ? 1 : 0.35
        color: filled && enabled ? (area.containsMouse ? Qt.lighter(hue, 1.12) : hue) : area.containsMouse ? "#253141" : "transparent"
        border.width: filled && enabled ? 0 : 1
        border.color: area.containsMouse ? hue : root.line
        Accessible.role: Accessible.Button
        Accessible.name: label
        Accessible.onPressAction: if (enabled) press()

        function press() {
            if (!root.drawn)
                return;
            pressed();
            if (word)
                root.send(word);
        }
        Label {
            anchors.centerIn: parent
            text: button.label
            color: button.filled && button.enabled ? "#092823" : button.hue
            font.weight: Font.DemiBold
        }
        MouseArea {
            id: area
            property int began: 0
            property int surface: 0
            anchors.fill: parent
            hoverEnabled: true
            cursorShape: Qt.PointingHandCursor
            onPressed: {
                began = button.subject;
                surface = root.surface;
            }
            onClicked: if (button.enabled && began === button.subject && surface === root.surface) button.press()
        }
    }

    // A titled block of text from AFK.
    component Block: Rectangle {
        id: block
        property string title
        property string content
        property color hue: root.ink

        visible: content !== ""
        width: parent.width
        height: words.y + words.height + 10
        radius: 10
        color: root.well
        border.width: 1
        border.color: root.line
        Label {
            id: heading
            x: 12
            y: 8
            text: block.title
            font.pixelSize: 11
            font.weight: Font.DemiBold
        }
        Label {
            id: words
            x: 12
            y: heading.y + heading.height + 3
            width: parent.width - 24
            text: block.content
            color: block.hue
            font.pixelSize: 14
            lineHeight: 1.15
            wrapMode: Text.Wrap
        }
    }

    PanelWindow {
        id: panel

        screen: root.home
        visible: root.ready && root.home !== null && !root.reopening
        color: "transparent"
        implicitWidth: 400
        implicitHeight: column.height + 28
        anchors.bottom: true
        anchors.right: true
        margins.bottom: 20
        margins.right: 20
        exclusiveZone: 0
        WlrLayershell.layer: WlrLayer.Overlay
        WlrLayershell.keyboardFocus: WlrKeyboardFocus.None
        WlrLayershell.namespace: "afk-pilot-companion"
        // The compositor closes the surface with its screen. Stop must
        // come back at once on another one.
        onClosed: {
            root.lost();
            root.reopening = true;
            reopen.restart();
        }
        onBackingWindowVisibleChanged: if (!backingWindowVisible) root.lost()

        Rectangle {
            id: sheet
            anchors.fill: parent
            radius: 20
            color: root.panelColor
            border.width: 1
            border.color: root.live && !root.view.muted ? "#4079efd1" : root.line

            Connections {
                target: sheet.Window.window
                function onAfterAnimating() {
                    root.prepared++;
                    root.look();
                }
                function onBeforeSynchronizing() {
                    root.synced = Math.min(root.synced + 1, root.prepared);
                }
                function onFrameSwapped() {
                    root.drew();
                }
            }
            // This one can come before or after drew.
            Connections {
                target: sheet.Window.window
                function onFrameSwapped() {
                    root.drewTerms();
                }
            }
            Connections {
                target: sheet.Window.window
                function onFrameSwapped() {
                    root.drewText();
                }
            }
            HoverHandler {
                id: gaze
            }

            Column {
                id: column
                x: 16
                y: 14
                width: parent.width - 32
                spacing: 12

                Item {
                    width: parent.width
                    height: 62

                    Item {
                        id: esc
                        property var frame: root.frames[root.pose()] || ({ src: "", z: 0, bang: -1 })
                        width: 96
                        height: 62
                        Image {
                            y: 14
                            width: 96
                            height: 48
                            smooth: false
                            source: esc.frame.src
                        }
                        Label {
                            x: 62
                            y: -2
                            text: "zzZ".slice(0, esc.frame.z)
                            color: "#2a9a80"
                            font.family: "monospace"
                            font.weight: Font.Bold
                        }
                        Label {
                            visible: esc.frame.bang >= 0
                            x: esc.frame.bang * 4
                            y: 0
                            text: "!"
                            color: "#e07a5f"
                            font.pixelSize: 18
                            font.weight: Font.Bold
                        }
                    }
                    Column {
                        anchors.left: esc.right
                        anchors.leftMargin: 14
                        anchors.right: chrome.left
                        anchors.rightMargin: 8
                        y: 10
                        spacing: 4
                        Row {
                            spacing: 8
                            Rectangle {
                                width: 9
                                height: 9
                                radius: 5
                                anchors.verticalCenter: parent.verticalCenter
                                color: root.tone
                            }
                            Label {
                                // Never claim to listen with the microphone closed.
                                text: root.view.active && root.view.muted && ["Listening", "Hearing"].includes(root.view.state) ? "Muted" : root.view.state
                                color: root.ink
                                font.pixelSize: 19
                                font.weight: Font.DemiBold
                            }
                        }
                        Label {
                            width: parent.width
                            elide: Text.ElideRight
                            text: root.view.microphone || "No microphone selected"
                            font.pixelSize: 12
                        }
                    }
                    Row {
                        id: chrome
                        anchors.right: parent.right
                        spacing: 6
                        Action {
                            visible: root.view.active
                            width: 28
                            height: 28
                            label: root.collapsed ? "+" : "–"
                            hue: root.sub
                            Accessible.name: root.collapsed ? "Expand" : "Collapse"
                            onPressed: root.collapsed = !root.collapsed
                        }
                        Action {
                            width: 28
                            height: 28
                            label: "×"
                            hue: root.sub
                            word: "quit"
                            Accessible.name: "Quit Pilot"
                        }
                    }
                }

                Row {
                    width: parent.width
                    spacing: 10
                    Row {
                        id: meter
                        readonly property bool open: root.view.active && !root.view.muted
                        spacing: 3
                        anchors.verticalCenter: parent.verticalCenter
                        Repeater {
                            model: root.view.active ? 20 : 32
                            Rectangle {
                                required property int index
                                width: 6
                                height: 12
                                radius: 2
                                color: meter.open && root.level * 20 > index ? (index > 16 ? root.warn : root.accent) : root.line
                            }
                        }
                    }
                    Label {
                        text: root.view.muted ? "Muted" : meter.open ? "Mic on" : "Mic off"
                        color: root.view.muted ? root.warn : meter.open ? root.accent : root.sub
                        font.pixelSize: 12
                        font.weight: Font.DemiBold
                    }
                    Label {
                        visible: root.view.active
                        text: root.view.working ? "Browser working" : "Browser enabled"
                        color: root.view.working ? root.accent : root.sub
                        font.pixelSize: 12
                        font.weight: Font.DemiBold
                    }
                }

                Item {
                    visible: !root.small && !root.view.approval && (root.view.scope + root.view.transcript + root.view.detail) !== ""
                    width: parent.width
                    // Terms that Start accepts get more room.
                    height: Math.min(blocks.height, Math.max(80, (panel.screen ? panel.screen.height : 720) - (root.idle ? 310 : 260)), root.idle ? 600 : 420)
                    Flickable {
                        id: body
                        anchors.fill: parent
                        contentHeight: blocks.height
                        boundsBehavior: Flickable.StopAtBounds
                        clip: true
                        Column {
                            id: blocks
                            width: body.width - (body.contentHeight > body.height ? 10 : 0)
                            spacing: 8
                            // Consent comes first until the session starts.
                            // The name at the top can be cut short, so all of
                            // it is here too.
                            Column {
                                id: agreement
                                visible: !root.view.active && root.view.scope !== ""
                                width: parent.width
                                spacing: 8
                                Block {
                                    title: "Microphone"
                                    content: root.view.microphone
                                }
                                Block {
                                    title: root.live || root.view.microphone === "" ? "This session" : root.view.state === "Unavailable" ? "If you press Retry" : "If you press Start"
                                    content: root.view.scope
                                }
                            }
                            Block {
                                title: "You said"
                                content: root.view.transcript
                            }
                            Block {
                                title: root.view.state === "Unavailable" ? "What is wrong" : "Pilot"
                                content: root.view.detail
                                hue: root.view.state === "Unavailable" ? root.warn : root.ink
                            }
                            Block {
                                visible: root.view.active && content !== ""
                                title: "This session"
                                content: root.view.scope
                                hue: root.sub
                            }
                        }
                    }
                    Rectangle {
                        visible: body.contentHeight > body.height
                        anchors.right: parent.right
                        width: 4
                        radius: 2
                        color: root.sub
                        y: body.visibleArea.yPosition * body.height
                        height: body.visibleArea.heightRatio * body.height
                    }
                }

                Label {
                    visible: !root.small && !root.view.approval && text !== ""
                    width: parent.width
                    elide: Text.ElideRight
                    text: root.view.route ? "Model: " + root.view.route : ""
                    font.pixelSize: 12
                }

                // One question at a time, in place of the other text. Allow
                // waits until all of it has been drawn, in both versions if
                // there are two, see drewText. Decline does not.
                Rectangle {
                    visible: root.view.approval !== ""
                    width: parent.width
                    height: choices.y + choices.height + 12
                    radius: 10
                    color: root.well
                    border.width: 1
                    border.color: root.warn
                    Label {
                        id: asking
                        visible: !root.cramped
                        x: 12
                        y: 10
                        text: "Pilot needs your approval"
                        color: root.warn
                        font.weight: Font.DemiBold
                    }
                    Label {
                        visible: root.cramped
                        x: 12
                        y: asking.y
                        width: parent.width - 24
                        height: asking.height
                        text: root.readNote
                        color: root.warn
                        // One line, smaller if it has to be.
                        fontSizeMode: Text.HorizontalFit
                        minimumPixelSize: 8
                    }
                    Flickable {
                        id: question
                        x: 12
                        y: asking.y + asking.height + 6
                        width: parent.width - 24
                        height: Math.min(contentHeight, Math.max(60, (panel.screen ? panel.screen.height : 720) - 380), 360)
                        contentHeight: root.both ? stored.y + stored.height : wording.height
                        // Another layout moves the text, so readTo is wrong.
                        onContentHeightChanged: root.unreadText()
                        onWidthChanged: root.unreadText()
                        boundsBehavior: Flickable.StopAtBounds
                        clip: true
                        Label {
                            id: normal
                            visible: root.both
                            width: wording.width
                            text: "1. Normal reading order"
                            font.pixelSize: 11
                            font.weight: Font.DemiBold
                            wrapMode: Text.Wrap
                        }
                        Label {
                            id: wording
                            y: root.both ? normal.height + 3 : 0
                            width: parent.width - 8
                            text: root.view.approval
                            color: root.ink
                            font.pixelSize: 14
                            lineHeight: 1.15
                            wrapMode: Text.Wrap
                        }
                        Rectangle {
                            id: divider
                            visible: root.both
                            y: wording.y + wording.height + 8
                            width: wording.width
                            height: 1
                            color: root.line
                        }
                        Label {
                            id: exact
                            visible: root.both
                            y: divider.y + 9
                            width: wording.width
                            text: "2. Stored order, with codes for line breaks, extra spaces and non-English characters"
                            font.pixelSize: 11
                            font.weight: Font.DemiBold
                            wrapMode: Text.Wrap
                        }
                        Label {
                            id: stored
                            visible: root.both
                            y: exact.y + exact.height + 3
                            width: wording.width
                            text: root.order
                            color: root.ink
                            font.pixelSize: 14
                            lineHeight: 1.15
                            horizontalAlignment: Text.AlignLeft
                            wrapMode: Text.Wrap
                        }
                    }
                    Label {
                        id: more
                        readonly property bool below: question.contentY + question.height < question.contentHeight - 2
                        // Any excess can be scrolled, so it needs a way back even
                        // where below ignores it.
                        readonly property bool scrolls: question.contentHeight > question.height
                        x: 12
                        y: question.y + question.height + 6
                        width: parent.width - 24 - (scrolls ? onward.width + 8 : 0)
                        // Fixed while it scrolls: a note that changed the height
                        // of the panel could change fits, and so itself.
                        height: scrolls ? 30 : text ? implicitHeight : 0
                        verticalAlignment: Text.AlignVCenter
                        text: scrolls || !root.whole ? root.readNote : ""
                        font.pixelSize: 11
                        wrapMode: Text.Wrap
                    }
                    Rectangle {
                        visible: more.scrolls
                        x: question.x + question.width - 4
                        y: question.y + question.visibleArea.yPosition * question.height
                        width: 4
                        height: question.visibleArea.heightRatio * question.height
                        radius: 2
                        color: root.sub
                    }
                    // On to the first text not drawn yet, back or a page down.
                    // Each page still has to be drawn before it counts.
                    Action {
                        id: onward
                        readonly property real place: Math.floor(Math.min(root.readTo, question.contentHeight - question.height))
                        visible: more.scrolls
                        x: parent.width - width - 12
                        y: more.y
                        width: 104
                        height: 30
                        label: "Keep reading"
                        subject: root.turn
                        enabled: question.contentY > root.readTo || Math.abs(question.contentY - place) > 1
                        onPressed: {
                            question.cancelFlick();
                            question.contentY = place;
                        }
                    }
                    Row {
                        id: choices
                        x: 12
                        y: more.y + more.height + 8
                        width: parent.width - 24
                        spacing: 8
                        Action {
                            width: (parent.width - 8) / 2
                            label: "Allow once"
                            hue: root.accent
                            subject: root.reading
                            enabled: root.armed && root.whole && root.readArmed && !more.below
                            Accessible.description: root.readNote + "\n" + root.request
                            onPressed: root.send("allow " + root.ask)
                        }
                        Action {
                            width: (parent.width - 8) / 2
                            label: "Decline"
                            subject: root.turn
                            enabled: root.armed
                            onPressed: root.send("decline " + root.ask)
                        }
                    }
                }

                // Says why Start is off. Its height is fixed: a note that
                // changed it could push the terms out of view, go away and
                // come back without end.
                Label {
                    visible: root.idle
                    width: parent.width
                    height: 32
                    verticalAlignment: Text.AlignVCenter
                    text: root.startNote
                    font.pixelSize: 12
                    wrapMode: Text.Wrap
                }

                // Fixed places, so a state change never puts one button
                // where another was. The panel grows upwards.
                Row {
                    id: buttons
                    readonly property real slot: (width - 3 * spacing) / 4
                    width: parent.width
                    spacing: 8
                    Action {
                        width: buttons.slot
                        label: root.view.state === "Unavailable" ? "Retry" : "Start"
                        filled: true
                        hue: root.accent
                        subject: root.terms
                        enabled: root.canStart
                        Accessible.description: {
                            if (!root.readable)
                                return root.startNote;
                            const mic = root.view.microphone;
                            const source = mic ? "\nMicrophone\n" + mic : "";
                            return root.startNote + source + "\n" + root.view.scope;
                        }
                        onPressed: {
                            root.accepted = root.offer;
                            root.send("start " + root.offer);
                        }
                    }
                    Action {
                        width: buttons.slot
                        label: root.view.muted ? "Unmute" : "Mute"
                        word: root.view.muted ? "unmute" : "mute"
                        subject: root.mutes
                        enabled: root.view.active && !(root.view.muted && muteGuard.running)
                    }
                    Action {
                        width: buttons.slot
                        label: "Stop"
                        word: "stop"
                        filled: true
                        hue: root.warn
                    }
                    Action {
                        width: buttons.slot
                        label: "End"
                        word: "end"
                        enabled: root.live || root.starting
                    }
                }
            }
        }
    }
}
