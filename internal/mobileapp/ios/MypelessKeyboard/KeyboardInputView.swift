import UIKit

// Enables system keyboard click audio via UIDevice.current.playInputClick(),
// automatically respecting the system silent switch and Keyboard Clicks setting.
final class KeyboardInputView: UIInputView, UIInputViewAudioFeedback {
    var enableInputClicksWhenVisible: Bool { true }

    var preferredHeight: CGFloat = 0 {
        didSet {
            guard abs(oldValue - preferredHeight) > 0.5 else { return }
            invalidateIntrinsicContentSize()
        }
    }

    override var intrinsicContentSize: CGSize {
        CGSize(
            width: UIView.noIntrinsicMetric,
            height: preferredHeight > 0 ? preferredHeight : UIView.noIntrinsicMetric
        )
    }

    override init(frame: CGRect, inputViewStyle: UIInputView.Style) {
        super.init(frame: frame, inputViewStyle: inputViewStyle)
        allowsSelfSizing = true
        backgroundColor = .clear
        isOpaque = false
    }

    required init?(coder: NSCoder) { fatalError() }
}
