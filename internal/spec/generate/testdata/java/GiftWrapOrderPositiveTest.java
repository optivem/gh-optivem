// Copied from shop system-test/java/src/test/java/com/mycompany/myshop/systemtest/latest/acceptance/GiftWrapOrderPositiveTest.java at 9056c76b (rehearsal/71-gift-wrap-an-order), the retired WIP gate replaced by @Tag("wip").
package com.mycompany.myshop.systemtest.latest.acceptance;

import com.mycompany.myshop.systemtest.latest.acceptance.base.BaseAcceptanceTest;
import com.mycompany.myshop.testkit.channel.ChannelType;
import com.optivem.testing.Channel;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.TestTemplate;

class GiftWrapOrderPositiveTest extends BaseAcceptanceTest {
    @Tag("wip")
    @TestTemplate
    @Channel({ChannelType.UI, ChannelType.API})
    void shouldMarkOrderAsGiftWrapped() {
        scenario
                .when().placeOrder()
                    .withGiftWrap()
                .then().shouldSucceed()
                .and().order()
                    .isGiftWrapped();
    }

    @Tag("wip")
    @TestTemplate
    @Channel({ChannelType.UI, ChannelType.API})
    void shouldAddGiftWrappingFeeToOrderTotal() {
        scenario
                .given().product()
                    .withSku("DELL-XPS")
                    .withUnitPrice(100.00)
                .and().country()
                    .withCode("Taxfreeland")
                    .withTaxRate(0.00)
                .when().placeOrder()
                    .withSku("DELL-XPS")
                    .withQuantity(2)
                    .withCountry("Taxfreeland")
                    .withGiftWrap()
                .then().shouldSucceed()
                .and().order()
                    .hasTotalPrice(205.00);
    }
}
