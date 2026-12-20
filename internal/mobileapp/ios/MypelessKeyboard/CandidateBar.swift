import UIKit

final class CandidateBar: UIView {
    var send: ((PinyinSession.Event) -> Void)?
    private let composition = UILabel()
    private let row = UIStackView()
    private let punctuation = ["，", "。", "？", "！", "、"]
    private var events = [PinyinSession.Event?](repeating: nil, count: 7)

    override init(frame: CGRect) {
        super.init(frame: frame)
        composition.textColor = Palette.secondary
        composition.font = .systemFont(ofSize: 13)
        composition.lineBreakMode = .byTruncatingHead
        addSubview(composition)
        addSubview(row)
        row.distribution = .fillEqually
        for index in events.indices {
            let key = UIButton(type: .system)
            key.tintColor = Palette.primary
            key.titleLabel?.font = .systemFont(ofSize: 17, weight: .medium)
            key.titleLabel?.minimumScaleFactor = 0.68
            key.titleLabel?.adjustsFontSizeToFitWidth = true
            key.titleLabel?.lineBreakMode = .byTruncatingTail
            key.addAction(UIAction { [weak self] _ in
                if let event = self?.events[index] { self?.send?(event) }
            }, for: .touchUpInside)
            row.addArrangedSubview(key)
        }
    }

    required init?(coder: NSCoder) { fatalError() }

    override func layoutSubviews() {
        super.layoutSubviews()
        let top: CGFloat = composition.isHidden ? 0 : 17
        composition.frame = CGRect(x: 10, y: 0, width: bounds.width - 20, height: top)
        row.frame = CGRect(x: 0, y: top, width: bounds.width, height: bounds.height - top)
    }

    func show(_ session: PinyinSession, limit: Bool) {
        composition.isHidden = !session.composing
        composition.text = limit ? "最多输入 64 个按键" : session.preedit
        let idle = !session.composing && session.candidates.isEmpty
        let titles = idle ? punctuation : session.visible.map { $0.text }
        for (i, view) in row.arrangedSubviews.enumerated() {
            guard let button = view as? UIButton else { continue }
            if i == 0 || i == 6 {
                let left = i == 0
                button.setImage(UIImage(systemName: left ? "chevron.left" : "chevron.right"), for: .normal)
                button.accessibilityLabel = left ? "上一页" : "下一页"
                events[i] = (left ? session.page > 0 : session.more) ? .page(left ? -1 : 1) : nil
            } else if titles.indices.contains(i - 1) {
                button.setTitle(titles[i - 1], for: .normal)
                events[i] = idle ? .type(titles[i - 1]) : .pick(i - 1)
            } else {
                button.setTitle(nil, for: .normal)
                events[i] = nil
            }
            button.isEnabled = events[i] != nil
        }
        setNeedsLayout()
    }
}
