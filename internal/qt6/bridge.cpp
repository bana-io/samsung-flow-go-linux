#include "bridge.h"

#include <QApplication>
#include <QButtonGroup>
#include <QCheckBox>
#include <QClipboard>
#include <QComboBox>
#include <QDBusConnection>
#include <QDBusMessage>
#include <QDBusVariant>
#include <QDragEnterEvent>
#include <QDropEvent>
#include <QFileDialog>
#include <QFrame>
#include <QGuiApplication>
#include <QHBoxLayout>
#include <QIcon>
#include <QImage>
#include <QLabel>
#include <QLineEdit>
#include <QMainWindow>
#include <QMap>
#include <QMetaObject>
#include <QMimeData>
#include <QPalette>
#include <QPixmap>
#include <QProgressBar>
#include <QPushButton>
#include <QResizeEvent>
#include <QScrollArea>
#include <QSizePolicy>
#include <QStackedWidget>
#include <QStringList>
#include <QStyle>
#include <QStyleFactory>
#include <QStyleHints>
#include <QTimer>
#include <QToolButton>
#include <QUrl>
#include <QVBoxLayout>
#include <QVariant>
#include <QVector>
#include <QWidget>

#include <cstring>
#include <cstdlib>

namespace {

QIcon resolveIcon(const QString &name) {
    if (name.isEmpty()) {
        return QIcon();
    }
    QIcon ic = QIcon::fromTheme(name);
    if (!ic.isNull()) {
        return ic;
    }
    if (name.endsWith("-symbolic")) {
        QString base = name.left(name.size() - 9);
        ic = QIcon::fromTheme(base);
        if (!ic.isNull()) {
            return ic;
        }
    }

    static const QMap<QString, QStringList> fallbacks = {
        {"phone-symbolic", {"phone", "smartphone", "device-phone", "pda"}},
        {"mail-send-receive-symbolic", {"mail-send-receive", "mail-send", "document-send"}},
        {"preferences-system-notifications-symbolic", {"notifications", "preferences-desktop-notification", "dialog-information"}},
        {"emblem-system-symbolic", {"preferences-system", "configure", "settings-configure"}},
        {"edit-paste-symbolic", {"edit-paste", "klipper"}},
        {"notifications-disabled-symbolic", {"notifications-disabled", "notification-disabled", "audio-volume-muted"}},
        {"mail-attachment-symbolic", {"mail-attachment", "document-open"}},
        {"folder-open-symbolic", {"folder-open", "document-open-folder"}},
        {"window-close-symbolic", {"window-close", "dialog-close"}},
        {"user-trash-symbolic", {"user-trash", "edit-delete"}},
        {"network-wireless-symbolic", {"network-wireless", "network-wireless-connected-100"}},
        {"bluetooth-active-symbolic", {"bluetooth-active", "network-bluetooth", "preferences-system-bluetooth"}},
    };
    if (fallbacks.contains(name)) {
        for (const QString &alt : fallbacks.value(name)) {
            ic = QIcon::fromTheme(alt);
            if (!ic.isNull()) {
                return ic;
            }
        }
    }
    if (name.contains("folder")) {
        return QApplication::style()->standardIcon(QStyle::SP_DirOpenIcon);
    }
    if (name.contains("close")) {
        return QApplication::style()->standardIcon(QStyle::SP_TitleBarCloseButton);
    }
    if (name.contains("trash")) {
        return QApplication::style()->standardIcon(QStyle::SP_TrashIcon);
    }
    if (name.contains("attachment")) {
        return QApplication::style()->standardIcon(QStyle::SP_FileIcon);
    }
    return QIcon();
}

void attachSignalCleanup(QObject *obj, uintptr_t id) {
    QObject::connect(obj, &QObject::destroyed, [id]() {
        goQtSignalRelease(id);
    });
}

void repolish(QWidget *w) {
    if (!w) return;
    w->style()->unpolish(w);
    w->style()->polish(w);
    w->update();
}

struct AppHolder {
    QApplication *qapp = nullptr;
    uintptr_t activateCbId = 0;
};

QString g_baseQSS;
int g_requestedScheme = 0; // 0=Follow System, 1=Force Light, 2=Force Dark
int g_lastAppliedDark = -1;
bool g_applyingTheme = false;

// Queries xdg-desktop-portal org.freedesktop.appearance color-scheme:
// returns 1 if dark, 0 if light, -1 if unavailable/no preference.
int queryPortalColorScheme() {
    QDBusConnection bus = QDBusConnection::sessionBus();
    if (!bus.isConnected()) {
        return -1;
    }
    QDBusMessage call = QDBusMessage::createMethodCall(
        QStringLiteral("org.freedesktop.portal.Desktop"),
        QStringLiteral("/org/freedesktop/portal/desktop"),
        QStringLiteral("org.freedesktop.portal.Settings"),
        QStringLiteral("Read")
    );
    call << QStringLiteral("org.freedesktop.appearance") << QStringLiteral("color-scheme");
    QDBusMessage reply = bus.call(call, QDBus::Block, 500);
    if (reply.type() != QDBusMessage::ReplyMessage || reply.arguments().isEmpty()) {
        return -1;
    }
    QVariant outer = reply.arguments().at(0);
    if (outer.canConvert<QDBusVariant>()) {
        outer = outer.value<QDBusVariant>().variant();
    }
    if (outer.canConvert<QDBusVariant>()) {
        outer = outer.value<QDBusVariant>().variant();
    }
    bool ok = false;
    uint val = outer.toUInt(&ok);
    if (!ok) {
        return -1;
    }
    if (val == 1) return 1; // prefer-dark
    if (val == 2) return 0; // prefer-light
    return -1;              // 0 = no preference
}

bool detectSystemDarkMode() {
    int portal = queryPortalColorScheme();
    if (portal == 1) return true;
    if (portal == 0) return false;

    if (auto *hints = QGuiApplication::styleHints()) {
        Qt::ColorScheme cs = hints->colorScheme();
        if (cs == Qt::ColorScheme::Dark) return true;
        if (cs == Qt::ColorScheme::Light) return false;
    }
    if (qApp) {
        return qApp->palette().color(QPalette::Window).lightness() < 128;
    }
    return false;
}

QPalette makeDarkPalette() {
    QPalette p;
    const QColor window(30, 30, 32);
    const QColor base(40, 40, 44);
    const QColor altBase(48, 48, 52);
    const QColor button(52, 52, 56);
    const QColor text(242, 242, 245);
    const QColor disabledText(128, 128, 134);
    const QColor placeholder(154, 154, 162);
    const QColor highlight(53, 132, 228);

    p.setColor(QPalette::Window, window);
    p.setColor(QPalette::WindowText, text);
    p.setColor(QPalette::Base, base);
    p.setColor(QPalette::AlternateBase, altBase);
    p.setColor(QPalette::ToolTipBase, base);
    p.setColor(QPalette::ToolTipText, text);
    p.setColor(QPalette::Text, text);
    p.setColor(QPalette::Button, button);
    p.setColor(QPalette::ButtonText, text);
    p.setColor(QPalette::BrightText, Qt::white);
    p.setColor(QPalette::Link, QColor(98, 160, 234));
    p.setColor(QPalette::Highlight, highlight);
    p.setColor(QPalette::HighlightedText, Qt::white);
    p.setColor(QPalette::PlaceholderText, placeholder);
    p.setColor(QPalette::Mid, QColor(72, 72, 78));
    p.setColor(QPalette::Dark, QColor(20, 20, 22));
    p.setColor(QPalette::Light, QColor(74, 74, 80));

    p.setColor(QPalette::Disabled, QPalette::WindowText, disabledText);
    p.setColor(QPalette::Disabled, QPalette::Text, disabledText);
    p.setColor(QPalette::Disabled, QPalette::ButtonText, disabledText);
    return p;
}

QPalette makeLightPalette() {
    QPalette p;
    const QColor window(246, 245, 244);
    const QColor base(255, 255, 255);
    const QColor altBase(240, 239, 238);
    const QColor button(235, 235, 234);
    const QColor text(30, 30, 32);
    const QColor disabledText(150, 150, 154);
    const QColor placeholder(110, 110, 116);
    const QColor highlight(53, 132, 228);

    p.setColor(QPalette::Window, window);
    p.setColor(QPalette::WindowText, text);
    p.setColor(QPalette::Base, base);
    p.setColor(QPalette::AlternateBase, altBase);
    p.setColor(QPalette::ToolTipBase, base);
    p.setColor(QPalette::ToolTipText, text);
    p.setColor(QPalette::Text, text);
    p.setColor(QPalette::Button, button);
    p.setColor(QPalette::ButtonText, text);
    p.setColor(QPalette::BrightText, Qt::white);
    p.setColor(QPalette::Link, QColor(28, 113, 216));
    p.setColor(QPalette::Highlight, highlight);
    p.setColor(QPalette::HighlightedText, Qt::white);
    p.setColor(QPalette::PlaceholderText, placeholder);
    p.setColor(QPalette::Mid, QColor(200, 200, 204));
    p.setColor(QPalette::Dark, QColor(160, 160, 166));
    p.setColor(QPalette::Light, Qt::white);

    p.setColor(QPalette::Disabled, QPalette::WindowText, disabledText);
    p.setColor(QPalette::Disabled, QPalette::Text, disabledText);
    p.setColor(QPalette::Disabled, QPalette::ButtonText, disabledText);
    return p;
}

void applyEffectiveTheme(bool forceReapply = false) {
    if (!qApp || g_applyingTheme) return;
    bool useDark = false;
    if (g_requestedScheme == 2) {
        useDark = true;
    } else if (g_requestedScheme == 1) {
        useDark = false;
    } else {
        useDark = detectSystemDarkMode();
    }

    int darkInt = useDark ? 1 : 0;
    if (!forceReapply && g_lastAppliedDark == darkInt) {
        return;
    }

    g_applyingTheme = true;
    g_lastAppliedDark = darkInt;

    if (auto *hints = QGuiApplication::styleHints()) {
        if (g_requestedScheme == 0) {
            hints->setColorScheme(Qt::ColorScheme::Unknown);
        } else {
            hints->setColorScheme(useDark ? Qt::ColorScheme::Dark : Qt::ColorScheme::Light);
        }
    }
    qApp->setPalette(useDark ? makeDarkPalette() : makeLightPalette());
    if (!g_baseQSS.isEmpty()) {
        qApp->setStyleSheet(g_baseQSS);
    }
    g_applyingTheme = false;
}

class ToastOverlayWidget : public QWidget {
public:
    explicit ToastOverlayWidget(QWidget *child, QWidget *parent = nullptr) : QWidget(parent) {
        auto *lay = new QVBoxLayout(this);
        lay->setContentsMargins(0, 0, 0, 0);
        lay->setSpacing(0);
        if (child) {
            lay->addWidget(child);
        }

        toastLabel_ = new QLabel(this);
        toastLabel_->setObjectName("sfToastLabel");
        toastLabel_->setWordWrap(true);
        toastLabel_->setAlignment(Qt::AlignCenter);
        toastLabel_->hide();

        toastTimer_ = new QTimer(this);
        toastTimer_->setSingleShot(true);
        QObject::connect(toastTimer_, &QTimer::timeout, this, [this]() {
            toastLabel_->hide();
        });
    }

    void showToast(const QString &msg) {
        toastLabel_->setText(msg);
        toastLabel_->adjustSize();
        positionToast();
        toastLabel_->show();
        toastLabel_->raise();
        toastTimer_->start(3200);
    }

    void setDropCallback(uintptr_t cbId) {
        dropCbId_ = cbId;
        setAcceptDrops(true);
        attachSignalCleanup(this, cbId);
    }

protected:
    void resizeEvent(QResizeEvent *ev) override {
        QWidget::resizeEvent(ev);
        positionToast();
    }

    void dragEnterEvent(QDragEnterEvent *ev) override {
        if (dropCbId_ != 0 && ev->mimeData() && ev->mimeData()->hasUrls()) {
            for (const QUrl &u : ev->mimeData()->urls()) {
                if (u.isLocalFile()) {
                    ev->acceptProposedAction();
                    return;
                }
            }
        }
        ev->ignore();
    }

    void dropEvent(QDropEvent *ev) override {
        if (dropCbId_ == 0 || !ev->mimeData() || !ev->mimeData()->hasUrls()) {
            ev->ignore();
            return;
        }
        QStringList paths;
        for (const QUrl &u : ev->mimeData()->urls()) {
            if (u.isLocalFile()) {
                QString p = u.toLocalFile();
                if (!p.isEmpty()) {
                    paths.append(p);
                }
            }
        }
        if (!paths.isEmpty()) {
            ev->acceptProposedAction();
            QByteArray joined = paths.join('\n').toUtf8();
            goQtDropFiles(dropCbId_, joined.constData());
        } else {
            ev->ignore();
        }
    }

private:
    void positionToast() {
        if (!toastLabel_) return;
        int maxW = qMax(240, width() - 64);
        toastLabel_->setMaximumWidth(maxW);
        toastLabel_->adjustSize();
        QSize sz = toastLabel_->sizeHint();
        int w = qMin(maxW, qMax(180, sz.width() + 28));
        int h = qMax(36, sz.height() + 14);
        int x = (width() - w) / 2;
        int y = qMax(16, height() - h - 24);
        toastLabel_->setGeometry(x, y, w, h);
    }

    QLabel *toastLabel_ = nullptr;
    QTimer *toastTimer_ = nullptr;
    uintptr_t dropCbId_ = 0;
};

class ToolbarViewWidget : public QWidget {
public:
    explicit ToolbarViewWidget(QWidget *parent = nullptr) : QWidget(parent) {
        rootLayout_ = new QVBoxLayout(this);
        rootLayout_->setContentsMargins(0, 0, 0, 0);
        rootLayout_->setSpacing(0);

        topBarsContainer_ = new QWidget(this);
        topBarsLayout_ = new QVBoxLayout(topBarsContainer_);
        topBarsLayout_->setContentsMargins(0, 0, 0, 0);
        topBarsLayout_->setSpacing(0);
        rootLayout_->addWidget(topBarsContainer_, 0);

        contentHost_ = new QWidget(this);
        contentLayout_ = new QVBoxLayout(contentHost_);
        contentLayout_->setContentsMargins(0, 0, 0, 0);
        contentLayout_->setSpacing(0);
        rootLayout_->addWidget(contentHost_, 1);
    }

    void addTopBar(QWidget *bar) {
        if (bar) {
            topBarsLayout_->addWidget(bar);
        }
    }

    void setContent(QWidget *content) {
        while (QLayoutItem *it = contentLayout_->takeAt(0)) {
            if (QWidget *w = it->widget()) {
                w->setParent(nullptr);
            }
            delete it;
        }
        if (content) {
            contentLayout_->addWidget(content, 1);
        }
    }

private:
    QVBoxLayout *rootLayout_ = nullptr;
    QWidget *topBarsContainer_ = nullptr;
    QVBoxLayout *topBarsLayout_ = nullptr;
    QWidget *contentHost_ = nullptr;
    QVBoxLayout *contentLayout_ = nullptr;
};

class HeaderBarWidget : public QFrame {
public:
    explicit HeaderBarWidget(QWidget *parent = nullptr) : QFrame(parent) {
        setObjectName("sfHeaderBar");
        setFrameShape(QFrame::NoFrame);

        auto *lay = new QHBoxLayout(this);
        lay->setContentsMargins(12, 8, 12, 8);
        lay->setSpacing(10);

        startLay_ = new QHBoxLayout();
        startLay_->setContentsMargins(0, 0, 0, 0);
        startLay_->setSpacing(6);

        centerLay_ = new QHBoxLayout();
        centerLay_->setContentsMargins(0, 0, 0, 0);
        centerLay_->setSpacing(4);

        endLay_ = new QHBoxLayout();
        endLay_->setContentsMargins(0, 0, 0, 0);
        endLay_->setSpacing(6);

        lay->addLayout(startLay_, 0);
        lay->addStretch(1);
        lay->addLayout(centerLay_, 0);
        lay->addStretch(1);
        lay->addLayout(endLay_, 0);
    }

    void packStart(QWidget *w) {
        if (w) startLay_->addWidget(w);
    }

    void packEnd(QWidget *w) {
        if (w) endLay_->addWidget(w);
    }

    void setTitleWidget(QWidget *w) {
        while (QLayoutItem *it = centerLay_->takeAt(0)) {
            if (QWidget *old = it->widget()) {
                old->setParent(nullptr);
            }
            delete it;
        }
        if (w) centerLay_->addWidget(w);
    }

private:
    QHBoxLayout *startLay_ = nullptr;
    QHBoxLayout *centerLay_ = nullptr;
    QHBoxLayout *endLay_ = nullptr;
};

class ViewStackWidget;

class ViewSwitcherWidget : public QWidget {
public:
    explicit ViewSwitcherWidget(ViewStackWidget *stack, QWidget *parent = nullptr)
        : QWidget(parent), stack_(stack) {
        setObjectName("sfViewSwitcher");
        lay_ = new QHBoxLayout(this);
        lay_->setContentsMargins(0, 0, 0, 0);
        lay_->setSpacing(4);
        group_ = new QButtonGroup(this);
        group_->setExclusive(true);
    }

    void addTab(int idx, const QString &title, const QString &iconName);
    void setActiveIndex(int idx) {
        if (QAbstractButton *btn = group_->button(idx)) {
            btn->setChecked(true);
        }
    }

private:
    ViewStackWidget *stack_ = nullptr;
    QHBoxLayout *lay_ = nullptr;
    QButtonGroup *group_ = nullptr;
};

class ViewStackWidget : public QStackedWidget {
public:
    struct PageMeta {
        QString name;
        QString title;
        QString iconName;
    };

    explicit ViewStackWidget(QWidget *parent = nullptr) : QStackedWidget(parent) {}

    void addPage(QWidget *child, const QString &name, const QString &title, const QString &iconName) {
        int idx = addWidget(child);
        nameToIndex_[name] = idx;
        pages_.append({name, title, iconName});
        if (switcher_) {
            switcher_->addTab(idx, title, iconName);
            if (idx == currentIndex()) {
                switcher_->setActiveIndex(idx);
            }
        }
    }

    void setVisibleName(const QString &name) {
        if (!nameToIndex_.contains(name)) return;
        int idx = nameToIndex_.value(name);
        setCurrentIndex(idx);
        if (switcher_) {
            switcher_->setActiveIndex(idx);
        }
    }

    void attachSwitcher(ViewSwitcherWidget *sw) {
        switcher_ = sw;
        for (int i = 0; i < pages_.size(); ++i) {
            sw->addTab(i, pages_[i].title, pages_[i].iconName);
        }
        if (count() > 0) {
            sw->setActiveIndex(currentIndex());
        }
    }

private:
    QMap<QString, int> nameToIndex_;
    QVector<PageMeta> pages_;
    ViewSwitcherWidget *switcher_ = nullptr;
};

void ViewSwitcherWidget::addTab(int idx, const QString &title, const QString &iconName) {
    auto *btn = new QToolButton(this);
    btn->setObjectName("sfSwitcherTab");
    btn->setText(title);
    btn->setToolButtonStyle(Qt::ToolButtonTextBesideIcon);
    btn->setCheckable(true);
    QIcon ic = resolveIcon(iconName);
    if (!ic.isNull()) {
        btn->setIcon(ic);
        btn->setIconSize(QSize(16, 16));
    }
    group_->addButton(btn, idx);
    lay_->addWidget(btn);

    QObject::connect(btn, &QToolButton::clicked, this, [this, idx]() {
        if (stack_) {
            stack_->setCurrentIndex(idx);
        }
    });
}

class BannerWidget : public QFrame {
public:
    explicit BannerWidget(const QString &title, QWidget *parent = nullptr) : QFrame(parent) {
        setObjectName("sfBanner");
        setFrameShape(QFrame::NoFrame);
        auto *lay = new QHBoxLayout(this);
        lay->setContentsMargins(16, 8, 16, 8);
        lay->setSpacing(12);

        titleLbl_ = new QLabel(title, this);
        titleLbl_->setWordWrap(true);
        lay->addWidget(titleLbl_, 1);

        actionBtn_ = new QPushButton(this);
        actionBtn_->hide();
        lay->addWidget(actionBtn_, 0);

        hide();
    }

    void setTitle(const QString &title) {
        titleLbl_->setText(title);
    }

    void setButtonLabel(const QString &label) {
        actionBtn_->setText(label);
        actionBtn_->setVisible(!label.isEmpty());
    }

    void setRevealed(bool revealed) {
        setVisible(revealed);
    }

    void onButtonClicked(uintptr_t cbId) {
        QObject::connect(actionBtn_, &QPushButton::clicked, [cbId]() {
            goQtSignalDispatch(cbId);
        });
        attachSignalCleanup(actionBtn_, cbId);
    }

private:
    QLabel *titleLbl_ = nullptr;
    QPushButton *actionBtn_ = nullptr;
};

class StatusPageWidget : public QWidget {
public:
    StatusPageWidget(const QString &iconName, const QString &title, const QString &desc, QWidget *parent = nullptr)
        : QWidget(parent) {
        auto *outer = new QVBoxLayout(this);
        outer->setContentsMargins(32, 32, 32, 32);
        outer->setSpacing(14);
        outer->addStretch(1);

        QIcon ic = resolveIcon(iconName);
        if (!ic.isNull()) {
            auto *iconLbl = new QLabel(this);
            iconLbl->setPixmap(ic.pixmap(64, 64));
            iconLbl->setAlignment(Qt::AlignCenter);
            outer->addWidget(iconLbl, 0, Qt::AlignHCenter);
        }

        auto *titleLbl = new QLabel(title, this);
        titleLbl->setProperty("sfClass", "title-1");
        titleLbl->setAlignment(Qt::AlignCenter);
        titleLbl->setWordWrap(true);
        outer->addWidget(titleLbl, 0, Qt::AlignHCenter);

        auto *descLbl = new QLabel(desc, this);
        descLbl->setProperty("sfClass", "meta-caption");
        descLbl->setAlignment(Qt::AlignCenter);
        descLbl->setWordWrap(true);
        descLbl->setMaximumWidth(560);
        outer->addWidget(descLbl, 0, Qt::AlignHCenter);

        childSlot_ = new QVBoxLayout();
        childSlot_->setContentsMargins(0, 8, 0, 0);
        childSlot_->setAlignment(Qt::AlignHCenter);
        outer->addLayout(childSlot_);

        outer->addStretch(1);
    }

    void setChild(QWidget *child) {
        while (QLayoutItem *it = childSlot_->takeAt(0)) {
            if (QWidget *w = it->widget()) {
                w->setParent(nullptr);
            }
            delete it;
        }
        if (child) {
            childSlot_->addWidget(child, 0, Qt::AlignHCenter);
        }
    }

private:
    QVBoxLayout *childSlot_ = nullptr;
};

class ActionRowWidget : public QFrame {
public:
    ActionRowWidget(const QString &title, const QString &subtitle, QWidget *parent = nullptr) : QFrame(parent) {
        setObjectName("sfActionRow");
        setFrameShape(QFrame::NoFrame);

        lay_ = new QHBoxLayout(this);
        lay_->setContentsMargins(14, 10, 14, 10);
        lay_->setSpacing(12);

        auto *textCol = new QVBoxLayout();
        textCol->setContentsMargins(0, 0, 0, 0);
        textCol->setSpacing(2);

        titleLbl_ = new QLabel(title, this);
        titleLbl_->setObjectName("sfRowTitle");
        titleLbl_->setWordWrap(true);
        textCol->addWidget(titleLbl_);

        subLbl_ = new QLabel(subtitle, this);
        subLbl_->setProperty("sfClass", "meta-caption");
        subLbl_->setWordWrap(true);
        subLbl_->setVisible(!subtitle.isEmpty());
        textCol->addWidget(subLbl_);

        lay_->addLayout(textCol, 1);
    }

    void setSubtitle(const QString &subtitle) {
        subLbl_->setText(subtitle);
        subLbl_->setVisible(!subtitle.isEmpty());
    }

    void addSuffix(QWidget *w) {
        if (w) {
            lay_->addWidget(w, 0, Qt::AlignVCenter);
        }
    }

private:
    QHBoxLayout *lay_ = nullptr;
    QLabel *titleLbl_ = nullptr;
    QLabel *subLbl_ = nullptr;
};

class SwitchRowWidget : public ActionRowWidget {
public:
    SwitchRowWidget(const QString &title, const QString &subtitle, QWidget *parent = nullptr)
        : ActionRowWidget(title, subtitle, parent) {
        check_ = new QCheckBox(this);
        check_->setObjectName("sfSwitch");
        addSuffix(check_);
    }

    bool active() const { return check_->isChecked(); }
    void setActive(bool v) { check_->setChecked(v); }
    void onChanged(uintptr_t cbId) {
        QObject::connect(check_, &QCheckBox::toggled, [cbId](bool) {
            goQtSignalDispatch(cbId);
        });
        attachSignalCleanup(check_, cbId);
    }

private:
    QCheckBox *check_ = nullptr;
};

class PreferencesGroupWidget : public QWidget {
public:
    PreferencesGroupWidget(const QString &title, const QString &desc, QWidget *parent = nullptr) : QWidget(parent) {
        auto *outer = new QVBoxLayout(this);
        outer->setContentsMargins(0, 0, 0, 12);
        outer->setSpacing(6);

        if (!title.isEmpty()) {
            auto *tLbl = new QLabel(title, this);
            tLbl->setProperty("sfClass", "title-3");
            outer->addWidget(tLbl);
        }
        if (!desc.isEmpty()) {
            auto *dLbl = new QLabel(desc, this);
            dLbl->setProperty("sfClass", "meta-caption");
            dLbl->setWordWrap(true);
            outer->addWidget(dLbl);
        }

        card_ = new QFrame(this);
        card_->setObjectName("sfPrefsCard");
        card_->setFrameShape(QFrame::NoFrame);
        rowsLay_ = new QVBoxLayout(card_);
        rowsLay_->setContentsMargins(0, 0, 0, 0);
        rowsLay_->setSpacing(0);
        outer->addWidget(card_);
    }

    void addRow(QWidget *row) {
        if (!row) return;
        if (rowsLay_->count() > 0) {
            auto *div = new QFrame(card_);
            div->setObjectName("sfDivider");
            div->setFrameShape(QFrame::HLine);
            div->setFixedHeight(1);
            rowsLay_->addWidget(div);
        }
        rowsLay_->addWidget(row);
    }

private:
    QFrame *card_ = nullptr;
    QVBoxLayout *rowsLay_ = nullptr;
};

class PreferencesPageWidget : public QScrollArea {
public:
    explicit PreferencesPageWidget(QWidget *parent = nullptr) : QScrollArea(parent) {
        setWidgetResizable(true);
        setFrameShape(QFrame::NoFrame);
        setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);

        auto *outer = new QWidget();
        auto *hLay = new QHBoxLayout(outer);
        hLay->setContentsMargins(20, 20, 20, 24);
        hLay->setAlignment(Qt::AlignHCenter | Qt::AlignTop);

        inner_ = new QWidget(outer);
        inner_->setMaximumWidth(760);
        inner_->setSizePolicy(QSizePolicy::Expanding, QSizePolicy::Preferred);
        groupsLay_ = new QVBoxLayout(inner_);
        groupsLay_->setContentsMargins(0, 0, 0, 0);
        groupsLay_->setSpacing(14);
        groupsLay_->setAlignment(Qt::AlignTop);

        hLay->addWidget(inner_, 1);
        setWidget(outer);
    }

    void addGroup(QWidget *grp) {
        if (grp) {
            groupsLay_->addWidget(grp);
        }
    }

private:
    QWidget *inner_ = nullptr;
    QVBoxLayout *groupsLay_ = nullptr;
};

} // namespace

extern "C" {

const char *sf_qt_version(void) {
    return qVersion();
}

void sf_qt_idle_add(uintptr_t id) {
    if (!qApp) return;
    QMetaObject::invokeMethod(qApp, [id]() {
        goQtIdleDispatch(id);
    }, Qt::QueuedConnection);
}

void sf_qt_load_qss(const char *qss) {
    if (!qApp || !qss) return;
    g_baseQSS = QString::fromUtf8(qss);
    applyEffectiveTheme(true);
}

void sf_qt_set_color_scheme(int scheme) {
    if (!qApp) return;
    g_requestedScheme = scheme;
    applyEffectiveTheme(false);
}

void *sf_qt_app_new(const char *app_id) {
    static int argc = 1;
    static char arg0[] = "samsung-flow";
    static char *argv[] = {arg0, nullptr};

    auto *holder = new AppHolder();
    holder->qapp = new QApplication(argc, argv);
    holder->qapp->setApplicationName("Samsung Flow");
    if (QStyle *fusion = QStyleFactory::create(QStringLiteral("Fusion"))) {
        holder->qapp->setStyle(fusion);
    }
    if (app_id && app_id[0] != '\0') {
        QGuiApplication::setDesktopFileName(QString::fromUtf8(app_id));
    }

    // Apply initial system theme immediately and keep in sync when system theme changes.
    applyEffectiveTheme(true);
    if (auto *hints = QGuiApplication::styleHints()) {
        QObject::connect(hints, &QStyleHints::colorSchemeChanged, holder->qapp, [](Qt::ColorScheme) {
            if (g_requestedScheme == 0) {
                applyEffectiveTheme(false);
            }
        });
    }
    QObject::connect(holder->qapp, &QGuiApplication::applicationStateChanged, holder->qapp, [](Qt::ApplicationState st) {
        if (st == Qt::ApplicationActive && g_requestedScheme == 0) {
            applyEffectiveTheme(false);
        }
    });
    return holder;
}

void sf_qt_app_on_activate(void *app, uintptr_t cb_id) {
    auto *holder = static_cast<AppHolder *>(app);
    if (!holder) return;
    holder->activateCbId = cb_id;
}

int sf_qt_app_run(void *app) {
    auto *holder = static_cast<AppHolder *>(app);
    if (!holder || !holder->qapp) return 1;
    if (holder->activateCbId != 0) {
        uintptr_t id = holder->activateCbId;
        QTimer::singleShot(0, holder->qapp, [id]() {
            goQtSignalDispatch(id);
        });
    }
    int rc = holder->qapp->exec();
    if (holder->activateCbId != 0) {
        goQtSignalRelease(holder->activateCbId);
        holder->activateCbId = 0;
    }
    return rc;
}

void sf_qt_app_quit(void *app) {
    auto *holder = static_cast<AppHolder *>(app);
    if (holder && holder->qapp) {
        holder->qapp->quit();
    }
}

void *sf_qt_window_new(const char *title, int width, int height) {
    auto *win = new QMainWindow();
    if (title) {
        win->setWindowTitle(QString::fromUtf8(title));
    }
    win->resize(width, height);
    return static_cast<QWidget *>(win);
}

void sf_qt_window_set_content(void *win, void *child) {
    auto *mw = qobject_cast<QMainWindow *>(static_cast<QWidget *>(win));
    if (mw && child) {
        mw->setCentralWidget(static_cast<QWidget *>(child));
    }
}

void sf_qt_window_present(void *win) {
    auto *w = static_cast<QWidget *>(win);
    if (w) {
        w->show();
        w->raise();
        w->activateWindow();
    }
}

void sf_qt_window_open_files_dialog(void *win, const char *title, uintptr_t cb_id) {
    auto *parent = static_cast<QWidget *>(win);
    auto *dlg = new QFileDialog(parent, title ? QString::fromUtf8(title) : QString());
    dlg->setFileMode(QFileDialog::ExistingFiles);
    dlg->setAttribute(Qt::WA_DeleteOnClose, true);
    QObject::connect(dlg, &QFileDialog::filesSelected, [cb_id](const QStringList &files) {
        QByteArray joined = files.join('\n').toUtf8();
        goQtFilesPicked(cb_id, joined.constData());
    });
    QObject::connect(dlg, &QFileDialog::rejected, [cb_id]() {
        goQtFilesPicked(cb_id, nullptr);
    });
    dlg->open();
}

void sf_qt_window_select_folder_dialog(void *win, const char *title, uintptr_t cb_id) {
    auto *parent = static_cast<QWidget *>(win);
    auto *dlg = new QFileDialog(parent, title ? QString::fromUtf8(title) : QString());
    dlg->setFileMode(QFileDialog::Directory);
    dlg->setOption(QFileDialog::ShowDirsOnly, true);
    dlg->setAttribute(Qt::WA_DeleteOnClose, true);
    QObject::connect(dlg, &QFileDialog::fileSelected, [cb_id](const QString &dir) {
        QByteArray path = dir.toUtf8();
        goQtFilesPicked(cb_id, path.constData());
    });
    QObject::connect(dlg, &QFileDialog::rejected, [cb_id]() {
        goQtFilesPicked(cb_id, nullptr);
    });
    dlg->open();
}

void sf_qt_widget_set_visible(void *w, int visible) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        qw->setVisible(visible != 0);
    }
}

void sf_qt_widget_set_sensitive(void *w, int enabled) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        qw->setEnabled(enabled != 0);
    }
}

void sf_qt_widget_set_hexpand(void *w, int expand) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        QSizePolicy sp = qw->sizePolicy();
        sp.setHorizontalPolicy(expand ? QSizePolicy::Expanding : QSizePolicy::Preferred);
        qw->setSizePolicy(sp);
        qw->setProperty("sfHExpand", expand != 0);
    }
}

void sf_qt_widget_set_vexpand(void *w, int expand) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        QSizePolicy sp = qw->sizePolicy();
        sp.setVerticalPolicy(expand ? QSizePolicy::Expanding : QSizePolicy::Preferred);
        qw->setSizePolicy(sp);
        qw->setProperty("sfVExpand", expand != 0);
    }
}

void sf_qt_widget_set_halign(void *w, int align) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        qw->setProperty("sfHAlign", align);
    }
}

void sf_qt_widget_set_valign(void *w, int align) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        qw->setProperty("sfVAlign", align);
    }
}

void sf_qt_widget_set_margins(void *w, int top, int bottom, int start, int end) {
    auto *qw = static_cast<QWidget *>(w);
    if (!qw) return;

    QString cls = qw->property("sfClass").toString();
    bool isBubble = cls.contains("flow-bubble-");
    if (isBubble || qobject_cast<QLabel *>(qw) != nullptr) {
        qw->setProperty("sfOuterTop", top);
        qw->setProperty("sfOuterBottom", bottom);
        qw->setProperty("sfOuterStart", start);
        qw->setProperty("sfOuterEnd", end);
        qw->setProperty("sfHasOuterMargins", true);
        return;
    }
    if (QLayout *lay = qw->layout()) {
        lay->setContentsMargins(start, top, end, bottom);
    } else {
        qw->setContentsMargins(start, top, end, bottom);
    }
}

void sf_qt_widget_set_size_request(void *w, int width, int height) {
    auto *qw = static_cast<QWidget *>(w);
    if (!qw) return;
    if (width > 0) qw->setMinimumWidth(width);
    if (height > 0) qw->setMinimumHeight(height);
}

void sf_qt_widget_add_class(void *w, const char *cls) {
    auto *qw = static_cast<QWidget *>(w);
    if (!qw || !cls) return;
    QString target = QString::fromUtf8(cls);
    QStringList list = qw->property("sfClass").toString().split(' ', Qt::SkipEmptyParts);
    if (!list.contains(target)) {
        list.append(target);
        qw->setProperty("sfClass", list.join(' '));
        repolish(qw);
    }
}

void sf_qt_widget_remove_class(void *w, const char *cls) {
    auto *qw = static_cast<QWidget *>(w);
    if (!qw || !cls) return;
    QString target = QString::fromUtf8(cls);
    QStringList list = qw->property("sfClass").toString().split(' ', Qt::SkipEmptyParts);
    if (list.removeAll(target) > 0) {
        qw->setProperty("sfClass", list.join(' '));
        repolish(qw);
    }
}

void sf_qt_widget_set_tooltip(void *w, const char *tip) {
    if (auto *qw = static_cast<QWidget *>(w)) {
        qw->setToolTip(tip ? QString::fromUtf8(tip) : QString());
    }
}

void sf_qt_widget_attach_file_drop(void *w, uintptr_t cb_id) {
    auto *qw = static_cast<QWidget *>(w);
    if (auto *overlay = dynamic_cast<ToastOverlayWidget *>(qw)) {
        overlay->setDropCallback(cb_id);
    }
}

void *sf_qt_toast_overlay_new(void *child) {
    return static_cast<QWidget *>(new ToastOverlayWidget(static_cast<QWidget *>(child)));
}

void sf_qt_toast_overlay_show(void *overlay, const char *message) {
    if (auto *ov = dynamic_cast<ToastOverlayWidget *>(static_cast<QWidget *>(overlay))) {
        ov->showToast(message ? QString::fromUtf8(message) : QString());
    }
}

void *sf_qt_toolbar_view_new(void) {
    return static_cast<QWidget *>(new ToolbarViewWidget());
}

void sf_qt_toolbar_view_add_top_bar(void *tv, void *bar) {
    if (auto *v = dynamic_cast<ToolbarViewWidget *>(static_cast<QWidget *>(tv))) {
        v->addTopBar(static_cast<QWidget *>(bar));
    }
}

void sf_qt_toolbar_view_set_content(void *tv, void *content) {
    if (auto *v = dynamic_cast<ToolbarViewWidget *>(static_cast<QWidget *>(tv))) {
        v->setContent(static_cast<QWidget *>(content));
    }
}

void *sf_qt_header_bar_new(void) {
    return static_cast<QWidget *>(new HeaderBarWidget());
}

void sf_qt_header_bar_set_title_widget(void *hb, void *w) {
    if (auto *bar = dynamic_cast<HeaderBarWidget *>(static_cast<QWidget *>(hb))) {
        bar->setTitleWidget(static_cast<QWidget *>(w));
    }
}

void sf_qt_header_bar_pack_start(void *hb, void *w) {
    if (auto *bar = dynamic_cast<HeaderBarWidget *>(static_cast<QWidget *>(hb))) {
        bar->packStart(static_cast<QWidget *>(w));
    }
}

void sf_qt_header_bar_pack_end(void *hb, void *w) {
    if (auto *bar = dynamic_cast<HeaderBarWidget *>(static_cast<QWidget *>(hb))) {
        bar->packEnd(static_cast<QWidget *>(w));
    }
}

void *sf_qt_view_stack_new(void) {
    return static_cast<QWidget *>(new ViewStackWidget());
}

void sf_qt_view_stack_add_page(void *stack, void *child, const char *name, const char *title, const char *icon_name) {
    if (auto *vs = dynamic_cast<ViewStackWidget *>(static_cast<QWidget *>(stack))) {
        vs->addPage(
            static_cast<QWidget *>(child),
            name ? QString::fromUtf8(name) : QString(),
            title ? QString::fromUtf8(title) : QString(),
            icon_name ? QString::fromUtf8(icon_name) : QString()
        );
    }
}

void sf_qt_view_stack_set_visible_name(void *stack, const char *name) {
    if (auto *vs = dynamic_cast<ViewStackWidget *>(static_cast<QWidget *>(stack))) {
        vs->setVisibleName(name ? QString::fromUtf8(name) : QString());
    }
}

void *sf_qt_view_switcher_new(void *stack) {
    auto *vs = dynamic_cast<ViewStackWidget *>(static_cast<QWidget *>(stack));
    auto *sw = new ViewSwitcherWidget(vs);
    if (vs) {
        vs->attachSwitcher(sw);
    }
    return static_cast<QWidget *>(sw);
}

void *sf_qt_banner_new(const char *title) {
    return static_cast<QWidget *>(new BannerWidget(title ? QString::fromUtf8(title) : QString()));
}

void sf_qt_banner_set_title(void *banner, const char *title) {
    if (auto *b = dynamic_cast<BannerWidget *>(static_cast<QWidget *>(banner))) {
        b->setTitle(title ? QString::fromUtf8(title) : QString());
    }
}

void sf_qt_banner_set_button_label(void *banner, const char *label) {
    if (auto *b = dynamic_cast<BannerWidget *>(static_cast<QWidget *>(banner))) {
        b->setButtonLabel(label ? QString::fromUtf8(label) : QString());
    }
}

void sf_qt_banner_set_revealed(void *banner, int revealed) {
    if (auto *b = dynamic_cast<BannerWidget *>(static_cast<QWidget *>(banner))) {
        b->setRevealed(revealed != 0);
    }
}

void sf_qt_banner_on_button_clicked(void *banner, uintptr_t cb_id) {
    if (auto *b = dynamic_cast<BannerWidget *>(static_cast<QWidget *>(banner))) {
        b->onButtonClicked(cb_id);
    }
}

void *sf_qt_status_page_new(const char *icon_name, const char *title, const char *description) {
    return static_cast<QWidget *>(new StatusPageWidget(
        icon_name ? QString::fromUtf8(icon_name) : QString(),
        title ? QString::fromUtf8(title) : QString(),
        description ? QString::fromUtf8(description) : QString()
    ));
}

void sf_qt_status_page_set_child(void *sp, void *child) {
    if (auto *p = dynamic_cast<StatusPageWidget *>(static_cast<QWidget *>(sp))) {
        p->setChild(static_cast<QWidget *>(child));
    }
}

void *sf_qt_box_new(int vertical, int spacing) {
    auto *frame = new QFrame();
    frame->setFrameShape(QFrame::NoFrame);
    QBoxLayout *lay = vertical ? static_cast<QBoxLayout *>(new QVBoxLayout(frame))
                               : static_cast<QBoxLayout *>(new QHBoxLayout(frame));
    lay->setContentsMargins(0, 0, 0, 0);
    lay->setSpacing(spacing);
    frame->setProperty("sfVertical", vertical != 0);
    return static_cast<QWidget *>(frame);
}

void sf_qt_box_append(void *box, void *child) {
    auto *b = static_cast<QWidget *>(box);
    auto *c = static_cast<QWidget *>(child);
    if (!b || !c) return;
    auto *lay = qobject_cast<QBoxLayout *>(b->layout());
    if (!lay) return;

    bool isVert = b->property("sfVertical").toBool();
    int stretch = 0;
    if (isVert && c->property("sfVExpand").toBool()) {
        stretch = 1;
    } else if (!isVert && c->property("sfHExpand").toBool()) {
        stretch = 1;
    }

    Qt::Alignment align;
    if (c->property("sfHAlign").isValid()) {
        int ha = c->property("sfHAlign").toInt();
        if (ha == 1) align |= Qt::AlignLeft;
        else if (ha == 2) align |= Qt::AlignRight;
        else if (ha == 3) align |= Qt::AlignHCenter;
    }
    if (c->property("sfVAlign").isValid()) {
        int va = c->property("sfVAlign").toInt();
        if (va == 1) align |= Qt::AlignTop;
        else if (va == 2) align |= Qt::AlignBottom;
        else if (va == 3) align |= Qt::AlignVCenter;
    }

    QWidget *toAdd = c;
    if (c->property("sfHasOuterMargins").toBool()) {
        auto *wrap = new QWidget(b);
        auto *wLay = new QVBoxLayout(wrap);
        wLay->setContentsMargins(
            c->property("sfOuterStart").toInt(),
            c->property("sfOuterTop").toInt(),
            c->property("sfOuterEnd").toInt(),
            c->property("sfOuterBottom").toInt()
        );
        wLay->setSpacing(0);
        wLay->addWidget(c);
        toAdd = wrap;
    }

    if (align != Qt::Alignment()) {
        lay->addWidget(toAdd, stretch, align);
    } else {
        lay->addWidget(toAdd, stretch);
    }
}

void sf_qt_box_clear(void *box) {
    auto *b = static_cast<QWidget *>(box);
    if (!b || !b->layout()) return;
    QLayout *lay = b->layout();
    while (QLayoutItem *it = lay->takeAt(0)) {
        if (QWidget *w = it->widget()) {
            w->hide();
            w->setParent(nullptr);
            w->deleteLater();
        }
        delete it;
    }
}

void *sf_qt_scroll_area_new(void *child) {
    auto *sa = new QScrollArea();
    sa->setWidgetResizable(true);
    sa->setFrameShape(QFrame::NoFrame);
    sa->setHorizontalScrollBarPolicy(Qt::ScrollBarAlwaysOff);
    sa->setSizePolicy(QSizePolicy::Expanding, QSizePolicy::Expanding);
    sa->setProperty("sfHExpand", true);
    sa->setProperty("sfVExpand", true);

    if (auto *c = static_cast<QWidget *>(child)) {
        if (auto *lay = qobject_cast<QVBoxLayout *>(c->layout())) {
            lay->setAlignment(Qt::AlignTop);
        }
        sa->setWidget(c);
    }
    return static_cast<QWidget *>(sa);
}

void *sf_qt_clamp_new(int max_width, void *child) {
    auto *container = new QWidget();
    auto *hLay = new QHBoxLayout(container);
    hLay->setContentsMargins(0, 0, 0, 0);
    hLay->setSpacing(0);
    hLay->setAlignment(Qt::AlignHCenter | Qt::AlignTop);
    if (auto *c = static_cast<QWidget *>(child)) {
        c->setMaximumWidth(max_width);
        QSizePolicy sp = c->sizePolicy();
        sp.setHorizontalPolicy(QSizePolicy::Expanding);
        c->setSizePolicy(sp);
        if (auto *vLay = qobject_cast<QVBoxLayout *>(c->layout())) {
            vLay->setAlignment(Qt::AlignTop);
        }
        hLay->addWidget(c, 1);
    }
    return static_cast<QWidget *>(container);
}

void *sf_qt_separator_new(void) {
    auto *line = new QFrame();
    line->setObjectName("sfDivider");
    line->setFrameShape(QFrame::HLine);
    line->setFixedHeight(1);
    return static_cast<QWidget *>(line);
}

void *sf_qt_label_new(const char *text) {
    auto *lbl = new QLabel(text ? QString::fromUtf8(text) : QString());
    return static_cast<QWidget *>(lbl);
}

void sf_qt_label_set_text(void *lbl, const char *text) {
    if (auto *l = qobject_cast<QLabel *>(static_cast<QWidget *>(lbl))) {
        l->setText(text ? QString::fromUtf8(text) : QString());
    }
}

void sf_qt_label_set_wrap(void *lbl, int wrap) {
    if (auto *l = qobject_cast<QLabel *>(static_cast<QWidget *>(lbl))) {
        l->setWordWrap(wrap != 0);
    }
}

void sf_qt_label_set_selectable(void *lbl, int selectable) {
    if (auto *l = qobject_cast<QLabel *>(static_cast<QWidget *>(lbl))) {
        l->setTextInteractionFlags(selectable ? Qt::TextSelectableByMouse : Qt::NoTextInteraction);
    }
}

void sf_qt_label_set_xalign(void *lbl, float x) {
    if (auto *l = qobject_cast<QLabel *>(static_cast<QWidget *>(lbl))) {
        Qt::Alignment h = Qt::AlignHCenter;
        if (x <= 0.1f) h = Qt::AlignLeft;
        else if (x >= 0.9f) h = Qt::AlignRight;
        l->setAlignment(h | Qt::AlignVCenter);
    }
}

void *sf_qt_button_new(const char *label) {
    auto *btn = new QPushButton(label ? QString::fromUtf8(label) : QString());
    return static_cast<QWidget *>(btn);
}

void *sf_qt_icon_button_new(const char *icon_name) {
    auto *btn = new QPushButton();
    QIcon ic = resolveIcon(icon_name ? QString::fromUtf8(icon_name) : QString());
    if (!ic.isNull()) {
        btn->setIcon(ic);
        btn->setIconSize(QSize(18, 18));
    }
    btn->setProperty("sfClass", "icon-button");
    return static_cast<QWidget *>(btn);
}

void sf_qt_button_set_label(void *btn, const char *label) {
    if (auto *b = qobject_cast<QAbstractButton *>(static_cast<QWidget *>(btn))) {
        b->setText(label ? QString::fromUtf8(label) : QString());
    }
}

void sf_qt_button_on_clicked(void *btn, uintptr_t cb_id) {
    if (auto *b = qobject_cast<QAbstractButton *>(static_cast<QWidget *>(btn))) {
        QObject::connect(b, &QAbstractButton::clicked, [cb_id]() {
            goQtSignalDispatch(cb_id);
        });
        attachSignalCleanup(b, cb_id);
    }
}

void *sf_qt_icon_toggle_button_new(const char *icon_name) {
    auto *btn = new QToolButton();
    btn->setCheckable(true);
    QIcon ic = resolveIcon(icon_name ? QString::fromUtf8(icon_name) : QString());
    if (!ic.isNull()) {
        btn->setIcon(ic);
        btn->setIconSize(QSize(18, 18));
    }
    btn->setProperty("sfClass", "icon-toggle");
    return static_cast<QWidget *>(btn);
}

int sf_qt_toggle_button_get_active(void *btn) {
    if (auto *b = qobject_cast<QAbstractButton *>(static_cast<QWidget *>(btn))) {
        return b->isChecked() ? 1 : 0;
    }
    return 0;
}

void sf_qt_toggle_button_set_active(void *btn, int active) {
    if (auto *b = qobject_cast<QAbstractButton *>(static_cast<QWidget *>(btn))) {
        b->setChecked(active != 0);
    }
}

void sf_qt_toggle_button_on_toggled(void *btn, uintptr_t cb_id) {
    if (auto *b = qobject_cast<QAbstractButton *>(static_cast<QWidget *>(btn))) {
        QObject::connect(b, &QAbstractButton::toggled, [cb_id](bool) {
            goQtSignalDispatch(cb_id);
        });
        attachSignalCleanup(b, cb_id);
    }
}

void *sf_qt_entry_new(const char *placeholder) {
    auto *ent = new QLineEdit();
    if (placeholder) {
        ent->setPlaceholderText(QString::fromUtf8(placeholder));
    }
    return static_cast<QWidget *>(ent);
}

char *sf_qt_entry_get_text(void *ent) {
    if (auto *e = qobject_cast<QLineEdit *>(static_cast<QWidget *>(ent))) {
        QByteArray utf8 = e->text().toUtf8();
        char *copy = static_cast<char *>(std::malloc(static_cast<size_t>(utf8.size()) + 1));
        if (copy) {
            std::memcpy(copy, utf8.constData(), static_cast<size_t>(utf8.size()) + 1);
        }
        return copy;
    }
    return nullptr;
}

void sf_qt_entry_set_text(void *ent, const char *text) {
    if (auto *e = qobject_cast<QLineEdit *>(static_cast<QWidget *>(ent))) {
        e->setText(text ? QString::fromUtf8(text) : QString());
    }
}

void sf_qt_entry_on_activate(void *ent, uintptr_t cb_id) {
    if (auto *e = qobject_cast<QLineEdit *>(static_cast<QWidget *>(ent))) {
        QObject::connect(e, &QLineEdit::returnPressed, [cb_id]() {
            goQtSignalDispatch(cb_id);
        });
        attachSignalCleanup(e, cb_id);
    }
}

void *sf_qt_progress_bar_new(void) {
    auto *pb = new QProgressBar();
    pb->setRange(0, 1000);
    pb->setValue(0);
    pb->setTextVisible(false);
    pb->setFixedHeight(8);
    return static_cast<QWidget *>(pb);
}

void sf_qt_progress_bar_set_fraction(void *pb, double frac) {
    if (auto *p = qobject_cast<QProgressBar *>(static_cast<QWidget *>(pb))) {
        if (frac < 0.0) frac = 0.0;
        if (frac > 1.0) frac = 1.0;
        p->setValue(static_cast<int>(frac * 1000.0));
    }
}

void *sf_qt_image_from_file(const char *path, int pixel_size) {
    auto *lbl = new QLabel();
    if (path && path[0] != '\0') {
        QPixmap pm(QString::fromUtf8(path));
        if (!pm.isNull()) {
            lbl->setPixmap(pm.scaled(pixel_size, pixel_size, Qt::KeepAspectRatio, Qt::SmoothTransformation));
        }
    }
    lbl->setFixedSize(pixel_size, pixel_size);
    return static_cast<QWidget *>(lbl);
}

void *sf_qt_image_from_icon(const char *icon_name, int pixel_size) {
    auto *lbl = new QLabel();
    QIcon ic = resolveIcon(icon_name ? QString::fromUtf8(icon_name) : QString());
    if (!ic.isNull()) {
        lbl->setPixmap(ic.pixmap(pixel_size, pixel_size));
    }
    lbl->setFixedSize(pixel_size, pixel_size);
    return static_cast<QWidget *>(lbl);
}

void *sf_qt_prefs_page_new(void) {
    return static_cast<QWidget *>(new PreferencesPageWidget());
}

void sf_qt_prefs_page_add_group(void *page, void *grp) {
    if (auto *p = dynamic_cast<PreferencesPageWidget *>(static_cast<QWidget *>(page))) {
        p->addGroup(static_cast<QWidget *>(grp));
    }
}

void *sf_qt_prefs_group_new(const char *title, const char *description) {
    return static_cast<QWidget *>(new PreferencesGroupWidget(
        title ? QString::fromUtf8(title) : QString(),
        description ? QString::fromUtf8(description) : QString()
    ));
}

void sf_qt_prefs_group_add(void *grp, void *row) {
    if (auto *g = dynamic_cast<PreferencesGroupWidget *>(static_cast<QWidget *>(grp))) {
        g->addRow(static_cast<QWidget *>(row));
    }
}

void *sf_qt_action_row_new(const char *title, const char *subtitle) {
    return static_cast<QWidget *>(new ActionRowWidget(
        title ? QString::fromUtf8(title) : QString(),
        subtitle ? QString::fromUtf8(subtitle) : QString()
    ));
}

void sf_qt_action_row_set_subtitle(void *row, const char *subtitle) {
    if (auto *r = dynamic_cast<ActionRowWidget *>(static_cast<QWidget *>(row))) {
        r->setSubtitle(subtitle ? QString::fromUtf8(subtitle) : QString());
    }
}

void sf_qt_action_row_add_suffix(void *row, void *suffix) {
    if (auto *r = dynamic_cast<ActionRowWidget *>(static_cast<QWidget *>(row))) {
        r->addSuffix(static_cast<QWidget *>(suffix));
    }
}

void *sf_qt_switch_row_new(const char *title, const char *subtitle) {
    return static_cast<QWidget *>(new SwitchRowWidget(
        title ? QString::fromUtf8(title) : QString(),
        subtitle ? QString::fromUtf8(subtitle) : QString()
    ));
}

int sf_qt_switch_row_get_active(void *row) {
    if (auto *r = dynamic_cast<SwitchRowWidget *>(static_cast<QWidget *>(row))) {
        return r->active() ? 1 : 0;
    }
    return 0;
}

void sf_qt_switch_row_set_active(void *row, int active) {
    if (auto *r = dynamic_cast<SwitchRowWidget *>(static_cast<QWidget *>(row))) {
        r->setActive(active != 0);
    }
}

void sf_qt_switch_row_on_changed(void *row, uintptr_t cb_id) {
    if (auto *r = dynamic_cast<SwitchRowWidget *>(static_cast<QWidget *>(row))) {
        r->onChanged(cb_id);
    }
}

void *sf_qt_dropdown_new(const char **options, int count) {
    auto *cb = new QComboBox();
    for (int i = 0; i < count; ++i) {
        if (options[i]) {
            cb->addItem(QString::fromUtf8(options[i]));
        }
    }
    return static_cast<QWidget *>(cb);
}

int sf_qt_dropdown_get_selected(void *dd) {
    if (auto *cb = qobject_cast<QComboBox *>(static_cast<QWidget *>(dd))) {
        return cb->currentIndex();
    }
    return 0;
}

void sf_qt_dropdown_set_selected(void *dd, int idx) {
    if (auto *cb = qobject_cast<QComboBox *>(static_cast<QWidget *>(dd))) {
        if (idx >= 0 && idx < cb->count()) {
            cb->setCurrentIndex(idx);
        }
    }
}

void sf_qt_dropdown_on_changed(void *dd, uintptr_t cb_id) {
    if (auto *cb = qobject_cast<QComboBox *>(static_cast<QWidget *>(dd))) {
        QObject::connect(cb, &QComboBox::currentIndexChanged, [cb_id](int) {
            goQtSignalDispatch(cb_id);
        });
        attachSignalCleanup(cb, cb_id);
    }
}

void sf_qt_clipboard_watch_text(uintptr_t cb_id) {
    QClipboard *clip = QGuiApplication::clipboard();
    if (!clip) return;
    QObject::connect(clip, &QClipboard::dataChanged, [clip, cb_id]() {
        QString txt = clip->text();
        if (!txt.isEmpty()) {
            QByteArray utf8 = txt.toUtf8();
            goQtClipTextChanged(cb_id, utf8.constData());
        }
    });
}

void sf_qt_clipboard_set_text(const char *text) {
    QClipboard *clip = QGuiApplication::clipboard();
    if (clip && text) {
        clip->setText(QString::fromUtf8(text));
    }
}

void sf_qt_clipboard_set_png(const void *bytes, size_t len) {
    QClipboard *clip = QGuiApplication::clipboard();
    if (!clip || !bytes || len == 0) return;
    QImage img;
    if (img.loadFromData(static_cast<const uchar *>(bytes), static_cast<int>(len), "PNG")) {
        clip->setImage(img);
    }
}

} // extern "C"
